package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wizmcp "github.com/mudler/nib/mcp"
	"github.com/mudler/nib/types"
)

func TestRunCodeRegistration(t *testing.T) {
	s := newWarmTestSession(t)
	s.toolAllow = map[string]bool{"run_code": true}
	s.toolOptions(t.Context(), "", "")
	if len(s.schemaTools) != 0 || s.ToolCount() != 0 {
		t.Fatal("enabled without opt-in")
	}
	floor := s.SchemaBudget().Floor
	s.runCode = true
	s.toolOptions(t.Context(), "", "")
	if len(s.schemaTools) != 1 || s.schemaTools[0].Tool().Function.Name != "run_code" || s.ToolCount() != 1 || s.SchemaBudget().Floor <= floor {
		t.Fatal("missing registration or schema budget")
	}
	s.toolAllow = map[string]bool{"read": true}
	s.toolOptions(t.Context(), "", "")
	if len(s.schemaTools) != 0 {
		t.Fatal("ignored builtin_tools")
	}
}

func runCodeSession(t *testing.T) *Session {
	t.Helper()
	cfg := types.Config{Model: "test", BaseURL: "http://example.invalid/v1", BaseDir: t.TempDir(), WorkingDir: t.TempDir(), RunCode: true, ApprovalMode: types.ApprovalStrict}
	if err := os.WriteFile(filepath.Join(cfg.WorkingDir, "data.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	transports, err := wizmcp.StartTransports(ctx, cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(ctx, cfg, Callbacks{}, transports...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRunCodeFilesystem(t *testing.T) {
	s := runCodeSession(t)
	td := s.runCodeDefinition(t.Context(), s.newApprovalTurn())
	ref := td.Tool().Function.Description
	for _, want := range []string{"sdk.glob(", "sdk.read(", "sdk.grep(", "Read file with line numbers", "total_lines"} {
		if !strings.Contains(ref, want) {
			t.Fatalf("missing %q in %s", want, ref)
		}
	}
	out, _, err := td.Execute(map[string]any{"code": `
		const count = sdk.glob({pat:"*.txt"}).count;
		const read = sdk.read({path:"data.txt"});
		return [count,read.content.includes("hello"),sdk.grep({pat:"hello"}).count];
	`})
	if err != nil || out != "[1,true,1]" {
		t.Fatalf("got %s, %v", out, err)
	}
	s.toolAllow = map[string]bool{"run_code": true, "read": true, "grep": true}
	s.hostNames["grep"] = true
	td = s.runCodeDefinition(t.Context(), s.newApprovalTurn())
	out, _, err = td.Execute(map[string]any{"code": `return Object.keys(sdk)`})
	if err != nil || out != `["read"]` {
		t.Fatalf("unexpected SDK %s, %v", out, err)
	}
}

func TestRunCodeApproval(t *testing.T) {
	s := runCodeSession(t)
	turn := s.newApprovalTurn()
	prompts := 0
	s.callbacks.OnToolCall = func(req ToolCallRequest) ToolCallResponse {
		prompts++
		if req.Name == "run_code" {
			return ToolCallResponse{Approved: true, AllowAllTurn: true}
		}
		if req.Name != "read" || req.Arguments != `{"path":"data.txt"}` {
			t.Fatalf("unexpected request %+v", req)
		}
		return ToolCallResponse{Approved: prompts == 2, AlwaysAllow: true, AllowAllTurn: true}
	}
	if !s.decideToolCallForTurn(ToolCallRequest{Name: "run_code"}, turn).Approved || turn.allowAll {
		t.Fatal("outer approval leaked")
	}
	td := s.runCodeDefinition(t.Context(), turn)
	// A later turn's grant must never apply to this definition.
	s.newApprovalTurn().allowAll = true
	code := map[string]any{"code": `
		if (!sdk.read({path:"data.txt"}).success) return false;
		return sdk.read({path:"data.txt"}).success;
	`}
	if _, _, err := td.Execute(code); err == nil || prompts != 3 || turn.allowAll || s.allowedTools["read"] {
		t.Fatalf("missing denial, prompts=%d err=%v", prompts, err)
	}
	s.autoApprove.Store(true)
	calls := 0
	s.callbacks.ToolPolicy = func(req ToolCallRequest) error {
		calls++
		return errors.New("private reason")
	}
	_, _, err := td.Execute(map[string]any{"code": `
		for(let i=0;i<33;i++){try{sdk.read({path:"data.txt"})}catch(e){}}
		return sdk.read({path:"data.txt"});
	`})
	if err == nil || calls != 32 || strings.Contains(err.Error(), "private") {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestRunCodeLimits(t *testing.T) {
	tool := &runCodeTool{ctx: t.Context()}
	for _, code := range []string{`return 'é'.repeat(40000)`, `throw 'x'.repeat(100000)`, `return sdk.run_code({})`, `return undefined`, `return (`} {
		if out, _, err := tool.Run(map[string]any{"code": code}); err == nil || out != "" || len(err.Error()) > runCodeBytes {
			t.Fatalf("%s returned %d bytes, %v", code, len(out), err)
		}
	}
	if out, _, err := tool.Run(map[string]any{"code": `return 'x'.repeat(65534)`}); err != nil || len(out) != runCodeBytes {
		t.Fatalf("boundary: %d bytes, %v", len(out), err)
	}
	if _, _, err := tool.Run(map[string]any{"code": `while(true){}`}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
}
