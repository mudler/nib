package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	wizmcp "github.com/mudler/nib/mcp"
	"github.com/mudler/nib/types"
	"github.com/mudler/xlog"
	openai "github.com/sashabaranov/go-openai"
)

// artifactBackend answers every request with "ok", summaries included, except
// that a user message "call NAME ARGS" is answered with that tool call.
type artifactBackend struct {
	mu   sync.Mutex
	reqs []openai.ChatCompletionRequest
}

func (b *artifactBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isModelProbe(r) {
		serveEmptyModels(w)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var req openai.ChatCompletionRequest
	_ = json.Unmarshal(body, &req)
	b.mu.Lock()
	b.reqs = append(b.reqs, req)
	id := fmt.Sprintf("call_%d", len(b.reqs))
	b.mu.Unlock()

	msg, finish := map[string]any{"role": "assistant", "content": "ok"}, "stop"
	last := req.Messages[len(req.Messages)-1]
	if call, ok := strings.CutPrefix(last.Content, "call "); ok && last.Role == "user" {
		name, args, _ := strings.Cut(call, " ")
		msg["content"] = nil
		msg["tool_calls"] = []any{map[string]any{"id": id, "type": "function", "index": 0,
			"function": map[string]any{"name": name, "arguments": args}}}
		finish = "tool_calls"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "fake", "object": "chat.completion", "model": "fake",
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 1, "total_tokens": 11},
	})
}

func (b *artifactBackend) last() openai.ChatCompletionRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reqs[len(b.reqs)-1]
}

// artifactTools are the offered tools that read artifacts, in request order.
func artifactTools(req openai.ChatCompletionRequest) []string {
	return slices.DeleteFunc(toolNames(req.Tools), func(n string) bool {
		return n != "read" && n != "read_artifact" && n != "search_artifacts"
	})
}

// hostServer serves one no-op tool per name over an in-memory transport.
func hostServer(t *testing.T, names ...string) sdkmcp.Transport {
	t.Helper()
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "host", Version: "v1"}, nil)
	for _, n := range names {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{Name: n, Description: "the host's " + n},
			func(context.Context, *sdkmcp.CallToolRequest, map[string]any) (*sdkmcp.CallToolResult, any, error) {
				return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "from the host"}}}, nil, nil
			})
	}
	srvT, cliT := sdkmcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx, srvT) }()
	return cliT
}

func artifactSession(t *testing.T, edit func(*types.Config), transports ...sdkmcp.Transport) (*Session, *artifactBackend) {
	t.Helper()
	xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("error"), ""))
	b := &artifactBackend{}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	cfg := types.Config{
		Model: "fake-model", APIKey: "fake-key", BaseURL: srv.URL + "/v1", BaseDir: t.TempDir(),
		ApprovalMode: types.ApprovalAuto,
		AgentOptions: types.AgentOptions{Iterations: 10, MaxAttempts: 1, MaxRetries: 1},
		Compaction:   types.CompactionConfig{MaxContextTokens: 100000, KeepRecent: 2},
	}
	if edit != nil {
		edit(&cfg)
	}
	s, err := NewSession(context.Background(), cfg, Callbacks{}, transports...)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, b
}

func sendAll(t *testing.T, s *Session, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if _, err := s.SendMessage(text); err != nil {
			t.Fatalf("SendMessage(%q): %v", text, err)
		}
	}
}

// compacted runs three turns, the first of which carries SECRET-42, and
// compacts them. It returns the note the compaction left.
func compacted(t *testing.T, s *Session) string {
	t.Helper()
	sendAll(t, s, "the code is SECRET-42", "second", "third")
	if before, after, err := s.CompactHistory(); err != nil || before == after {
		t.Fatalf("CompactHistory = %d, %d, %v", before, after, err)
	}
	for _, m := range s.ExportContext() {
		if strings.Contains(m.Content, "Earlier conversation compacted") {
			return m.Content
		}
	}
	t.Fatal("no compaction note in the context")
	return ""
}

// lastToolResult is the content of the last tool message of a request.
func lastToolResult(req openai.ChatCompletionRequest) string {
	for _, m := range slices.Backward(req.Messages) {
		if m.Role == "tool" {
			return m.Content
		}
	}
	return ""
}

// A program that embeds nib and brings only its own tools has no nib
// filesystem server. The note a compaction leaves must name a tool that this
// session offers, and that tool must return the text that was summarized.
func TestLibraryHostReadsCompactedHistory(t *testing.T) {
	for name, allow := range map[string][]string{
		"every built-in": nil,
		"allowlist":      {"read_artifact", "search_artifacts"},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := artifactSession(t, func(c *types.Config) { c.BuiltinTools = allow },
				HostTransport(hostServer(t, "read_file")))
			note := compacted(t, s)

			m := regexp.MustCompile(`use the (\w+) tool`).FindStringSubmatch(note)
			if m == nil {
				t.Fatalf("the note names no tool: %q", note)
			}
			sendAll(t, s, "call "+m[1]+` {"path":"artifact://1"}`)
			if !slices.Contains(toolNames(b.last().Tools), m[1]) {
				t.Fatalf("the note names %q, which is not offered; offered: %v", m[1], toolNames(b.last().Tools))
			}
			if got := lastToolResult(b.last()); !strings.Contains(got, "SECRET-42") {
				t.Fatalf("%s returned %q, want the summarized text", m[1], got)
			}
			if !strings.Contains(note, "search_artifacts") {
				t.Fatalf("the note does not name search_artifacts: %q", note)
			}
			sendAll(t, s, `call search_artifacts {"pattern":"secret-\\d+"}`)
			if got := lastToolResult(b.last()); !strings.Contains(got, "artifact://1, line 1") || !strings.Contains(got, "SECRET-42") {
				t.Fatalf("search_artifacts returned %q", got)
			}
		})
	}
}

// The tools appear with the first artifact, and the tools before them keep
// their place, so a chat that never compacts sends the same prompt as before.
func TestArtifactToolsAppearWithTheFirstArtifact(t *testing.T) {
	s, b := artifactSession(t, nil, HostTransport(hostServer(t, "read_file")))
	sendAll(t, s, "hello")
	before := toolNames(b.last().Tools)
	if got := artifactTools(b.last()); len(got) != 0 {
		t.Fatalf("offered before any artifact: %v", got)
	}
	compacted(t, s)
	sendAll(t, s, "go on")
	after := toolNames(b.last().Tools)
	want := append(slices.Clone(before), "read_artifact", "search_artifacts")
	if !slices.Equal(after, want) {
		t.Fatalf("tools after the compaction = %v, want %v", after, want)
	}
}

func TestArtifactToolsFollowTheAllowlist(t *testing.T) {
	for _, tc := range []struct {
		allow, offered []string
		says, not      string
	}{
		{[]string{"read_artifact"}, []string{"read_artifact"}, "read_artifact", "search_artifacts"},
		{[]string{"search_artifacts"}, []string{"search_artifacts"}, "search_artifacts", "read_artifact"},
		// Nothing can open the path, so the note does not offer it.
		{[]string{"none"}, nil, "", "artifact://"},
	} {
		t.Run(tc.allow[0], func(t *testing.T) {
			s, b := artifactSession(t, func(c *types.Config) { c.BuiltinTools = tc.allow },
				HostTransport(hostServer(t, "read_file")))
			note := compacted(t, s)
			if !strings.Contains(note, tc.says) || strings.Contains(note, tc.not) {
				t.Errorf("note = %q, want it to name %q and not %q", note, tc.says, tc.not)
			}
			sendAll(t, s, "go on")
			if got := artifactTools(b.last()); !slices.Equal(got, tc.offered) {
				t.Errorf("offered %v, want %v", got, tc.offered)
			}
		})
	}
}

// In a window too small for two more tools, the session goes on without them
// and the note does not mention them.
func TestArtifactToolsNeedRoomInTheWindow(t *testing.T) {
	s, b := artifactSession(t, func(c *types.Config) {
		c.BuiltinTools = []string{"read_artifact", "search_artifacts"}
		c.Compaction.MaxContextTokens = 4096
	})
	if note := compacted(t, s); strings.Contains(note, "artifact") {
		t.Errorf("note = %q", note)
	}
	sendAll(t, s, "go on")
	if got := artifactTools(b.last()); len(got) != 0 {
		t.Errorf("offered %v", got)
	}
}

// A session with nib's own filesystem server keeps its read and
// search_artifacts, and is offered nothing twice.
func TestFilesystemServerKeepsServingArtifacts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store := wizmcp.NewArtifactStore()
	transports, err := wizmcp.StartTransports(ctx, types.Config{WorkingDir: t.TempDir()}, nil, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	s, b := artifactSession(t, nil, transports...)
	s.UseArtifactStore(store)
	note := compacted(t, s)
	if !strings.Contains(note, "artifact://1 — use the read tool with this path to page through it, or use search_artifacts to search for specific content.") {
		t.Errorf("note = %q", note)
	}
	sendAll(t, s, `call read {"path":"artifact://1"}`)
	if got := lastToolResult(b.last()); !strings.Contains(got, "SECRET-42") {
		t.Errorf("read returned %q", got)
	}
	if got := artifactTools(b.last()); !slices.Equal(got, []string{"read", "search_artifacts"}) {
		t.Errorf("offered %v, want read and search_artifacts once each", got)
	}
}

// A chat saved by an older nib carries a note that names the read tool. The
// resumed session offers read_artifact for the same path.
func TestResumedLibraryHostReadsOldArtifact(t *testing.T) {
	s, b := artifactSession(t, func(c *types.Config) {
		c.InitialContext = []openai.ChatCompletionMessage{{Role: "user",
			Content: "SUMMARY\n\nFull conversation before compaction is available at artifact://13 — use the read tool with this path"}}
		c.InitialArtifacts = []types.Artifact{{ID: 13, Tool: "compaction", Content: "user: SECRET-42\n"}}
	}, HostTransport(hostServer(t, "read_file")))
	sendAll(t, s, `call read_artifact {"path":"artifact://13"}`)
	if got := lastToolResult(b.last()); !strings.Contains(got, "SECRET-42") {
		t.Fatalf("read_artifact returned %q", got)
	}
}

// The tools read the store the session uses now, not the one it started with.
func TestArtifactToolsFollowUseArtifactStore(t *testing.T) {
	s, b := artifactSession(t, nil)
	store := wizmcp.NewArtifactStore()
	s.UseArtifactStore(store)
	store.Save("bash", "SECRET-42")
	sendAll(t, s, `call read_artifact {"path":"artifact://1"}`)
	if got := lastToolResult(b.last()); !strings.Contains(got, "SECRET-42") {
		t.Fatalf("read_artifact returned %q", got)
	}
}

// A tool of the same name from elsewhere wins, as it does over every
// built-in, and the note does not send the model to it.
func TestForeignToolWinsOverArtifactTool(t *testing.T) {
	for name, wrap := range map[string]func(sdkmcp.Transport) sdkmcp.Transport{
		"host transport":  HostTransport,
		"plain transport": func(tr sdkmcp.Transport) sdkmcp.Transport { return tr },
	} {
		t.Run(name, func(t *testing.T) {
			s, b := artifactSession(t, nil, wrap(hostServer(t, "read_artifact")))
			note := compacted(t, s)
			if strings.Contains(note, "read_artifact") || !strings.Contains(note, "use search_artifacts") {
				t.Errorf("note = %q, want it to name search_artifacts only", note)
			}
			sendAll(t, s, `call read_artifact {"path":"artifact://1"}`)
			if got := lastToolResult(b.last()); got != "from the host" {
				t.Errorf("read_artifact returned %q, want the host's answer", got)
			}
			if got := artifactTools(b.last()); !slices.Equal(got, []string{"read_artifact", "search_artifacts"}) {
				t.Errorf("offered %v, want each name once", got)
			}
		})
	}
}

// Reading the session's own store needs no approval. The same name served by
// somebody else does.
func TestOwnArtifactToolsAreReadOnly(t *testing.T) {
	prompt := func(c *types.Config) { c.ApprovalMode = types.ApprovalPrompt }
	deny := func(ToolCallRequest) ToolCallResponse { return ToolCallResponse{} }
	s, _ := artifactSession(t, prompt)
	s.callbacks.OnToolCall = deny
	for _, n := range []string{"read_artifact", "search_artifacts"} {
		if s.ToolCallDenied(ToolCallRequest{Name: n, Arguments: "{}"}) {
			t.Errorf("%s asks for approval", n)
		}
	}
	s, _ = artifactSession(t, prompt, HostTransport(hostServer(t, "read_artifact")))
	s.callbacks.OnToolCall = deny
	if !s.ToolCallDenied(ToolCallRequest{Name: "read_artifact", Arguments: "{}"}) {
		t.Error("the host's read_artifact runs without approval")
	}
}

// When a turn compacts between two of its own steps, a request refers to the
// artifact only if it also offers the tool that reads it.
func TestMidTurnCompactionOffersArtifactTools(t *testing.T) {
	_, backend, _ := runMidTurn(t, []string{answer("FIRST", 7500), answer("SECOND", 7500), answer("THIRD", 10)})
	seen := false
	for i, r := range backend.turns() {
		offered := slices.Contains(r.tools, "read_artifact")
		if has := r.contains("artifact://1"); has != offered {
			t.Errorf("request %d: note present %v, read_artifact offered %v", i, has, offered)
		} else if has {
			seen = true
		}
	}
	if !seen {
		t.Fatal("no request carried the note")
	}
}

// A sub-agent reads the artifacts of the session that started it, since its
// task may refer to one.
func TestSubAgentReadsArtifact(t *testing.T) {
	s, b := artifactSession(t, nil, HostTransport(hostServer(t, "read_file")))
	compacted(t, s)
	sendAll(t, s, `call spawn_agent {"background":false,"task":"call read_artifact {\"path\":\"artifact://1\"}"}`)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, req := range b.reqs {
		if strings.Contains(lastToolResult(req), "SECRET-42") {
			return
		}
	}
	t.Fatal("no request carries the text the sub-agent read")
}
