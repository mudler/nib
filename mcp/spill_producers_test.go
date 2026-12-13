package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudler/nib/types"
)

func TestGrepSpillsBeyondMatchCap(t *testing.T) {
	root := t.TempDir()
	store := NewArtifactStoreIn(t.TempDir())
	defer store.Close()
	if err := os.WriteFile(filepath.Join(root, "input.txt"), []byte(strings.Repeat("match\n", 50)+"match last\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fs := newFileSystem(root)
	fs.limits = NewOutputLimitsPolicy(types.ToolOutputLimitsConfig{})
	fs.artifacts = store
	_, out, err := fs.grep(context.Background(), nil, grepFilesInput{Path: ".", Pat: "match"})
	if err != nil || len(out.Matches) != 50 || !strings.Contains(out.Spill, "artifact://1") {
		t.Fatal(out, err)
	}
	if got := store.Get(1).Content; !strings.Contains(got, ":1:match\n") || !strings.Contains(got, ":51:match last") {
		t.Fatal(got)
	}
}

func TestForegroundSpillPreservesEvictedOutput(t *testing.T) {
	store := NewArtifactStoreIn(t.TempDir())
	defer store.Close()
	var buf lockedBuffer
	buf.spill.store = store
	raw := "start" + strings.Repeat("x", bgMaxOutput) + "end"
	buf.Write([]byte(raw[:100]))
	buf.Write([]byte(raw[100:]))
	if got := buf.output(ResolveOutputLimits(types.ToolOutputLimitsConfig{}), store); !strings.Contains(got, "artifact://1") || store.Get(1).Content != raw {
		t.Fatal(got)
	}
}
