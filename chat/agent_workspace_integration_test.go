package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wizmcp "github.com/mudler/nib/mcp"
	openai "github.com/sashabaranov/go-openai"
)

// Exercise Cogito's private execution arguments through the shared MCP servers.
// A child-created file must be visible to its next shell call only in its tree.
func TestSpawnAgentWorktreeMCP(t *testing.T) {
	dir := worktreeRepo(t)
	t.Setenv("SHELL_CMD", "sh -c")
	var rootCalls, childCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		text := messageText(req.Messages)
		if strings.Contains(text, childGuidanceHeading) {
			switch childCalls.Add(1) {
			case 1:
				if !strings.Contains(text, "detached Git worktree") {
					t.Error("child did not receive its working directory")
				}
				guidanceReply(w, "write", map[string]any{"path": "input", "content": "child"})
				return
			case 2:
				guidanceReply(w, "bash", map[string]any{"script": "cat input > output"})
				return
			}
		} else if rootCalls.Add(1) == 1 {
			guidanceReply(w, "spawn_agent", map[string]any{"task": "make files", "background": false})
			return
		}
		guidanceReply(w, "", nil)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg := guidanceConfig(srv.URL)
	cfg.WorkingDir = dir
	transports, err := wizmcp.StartTransports(ctx, cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var root string
	s, err := NewSession(ctx, cfg, Callbacks{OnAgentEvent: func(e AgentEvent) {
		if e.Status == AgentStatusRunning {
			root = e.Worktree
		}
	}}, transports...)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SendMessage("delegate"); err != nil {
		t.Fatal(err)
	}
	if root == "" || root == dir {
		t.Fatalf("unexpected child root %q", root)
	}
	for _, name := range []string{"input", "output"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s leaked into parent", name)
		}
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != "child" {
			t.Errorf("child %s = %q (%v)", name, data, err)
		}
	}
}
