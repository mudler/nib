package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/nib/mcp"
	"github.com/mudler/nib/types"
)

func TestNativeToolSpills(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.go")
	if err := os.WriteFile(file, []byte("package main\nfunc Visible() {}\nfunc Hidden() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Session{artifacts: mcp.NewArtifactStoreIn(t.TempDir()), outputLimits: types.ToolOutputLimitsConfig{Budget: 12}}
	defer s.artifacts.Close()
	idx := indexTool{session: s, resolvePath: func(string) string { return file }}
	got, _, err := idx.Run(map[string]any{"path": "main.go"})
	if err != nil || !strings.Contains(got, "artifact://1") {
		t.Fatal(got, err)
	}
	s.outputLimits = types.ToolOutputLimitsConfig{}
	m := repoMapTool{session: s, resolvePath: func(string) string { return dir }, workerFactory: testMapFactory}
	got, _, err = m.Run(map[string]any{"budget": 1})
	if err != nil || !strings.Contains(got, "artifact://2") {
		t.Fatal(got, err)
	}
	reader := spillReadTool{store: s.artifacts}
	for _, uri := range []string{"artifact://1", "artifact://2"} {
		page, _, err := reader.Run(map[string]any{"uri": uri, "pattern": "hidden", "limit": float64(6)})
		if err != nil || !strings.HasSuffix(page, "\nHidden") {
			t.Fatal(page, err)
		}
	}
}

func TestHostTextSpill(t *testing.T) {
	ctx := context.Background()
	s := &Session{artifacts: mcp.NewArtifactStoreIn(t.TempDir())}
	defer s.artifacts.Close()
	raw := strings.Repeat("x", 3000) + "end"
	server := sdk.NewServer(&sdk.Implementation{Name: "server", Version: "v1"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "sample"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: raw}}}, nil, nil
	})
	st, ct := sdk.NewInMemoryTransports()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "client", Version: "v1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	client.AddSendingMiddleware(s.limitHostResults)
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "sample"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) == 0 || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, "artifact://1") || s.artifacts.Get(1).Content != raw {
		t.Fatal("host result was not recoverable")
	}
}
