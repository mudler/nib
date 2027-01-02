package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudler/nib/types"
)

func TestSpillRoundTrip(t *testing.T) {
	root := t.TempDir()
	store := NewArtifactStoreIn(root)
	defer store.Close()
	limits := ResolveOutputLimits(types.ToolOutputLimitsConfig{})
	raw := "\x1b[31mred\x1b[0m\n" + strings.Repeat("repeat\n", 5) + strings.Repeat("x", 3000) + "hidden\n"
	preview := LimitOutput(raw, "bash", limits, store)
	if !strings.Contains(preview, "spill_read") || !strings.Contains(preview, "artifact://1") || strings.Contains(preview, "hidden") {
		t.Fatalf("bad preview: %s", preview)
	}
	path := store.files[1]
	data, err := os.ReadFile(path)
	if err != nil || string(data) != raw || store.items[1].Content != "" || filepath.Dir(filepath.Dir(path)) != root {
		t.Fatal("expected original on disk under session root", err)
	}
	page, err := store.ReadSpill("artifact://1", 0, 6, "HIDDEN")
	if err != nil || !strings.HasSuffix(page, "\nhidden") {
		t.Fatal(page, err)
	}
	page, err = store.ReadSpill("artifact://1", 5, 3, "")
	if err != nil || !strings.HasSuffix(page, "\nred") {
		t.Fatal(page, err)
	}
	for _, uri := range []string{"artifact://1/../2", "artifact://2", path} {
		if _, err := store.ReadSpill(uri, 0, 0, ""); err == nil {
			t.Fatalf("read invalid URI %s", uri)
		}
	}
	if _, err := store.ReadSpill("artifact://1", 0, 0, "["); err == nil {
		t.Fatal("accepted invalid regex")
	}
	restored := NewArtifactStoreIn(root)
	defer restored.Close()
	restored.Restore(store.Snapshot())
	if restored.Get(1).Content != raw {
		t.Fatal("resume lost original")
	}
	store.Replace(nil)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("old session file retained")
	}
	if store.Get(1) != nil {
		t.Fatal("replaced session leaked")
	}
}

func TestSpillDefaultBudgetAndOptOut(t *testing.T) {
	store := NewArtifactStoreIn(t.TempDir())
	defer store.Close()
	raw := "abc\ndef\nghi"
	cfg := types.ToolOutputLimitsConfig{Budget: 8, HeadBudget: 2}
	if got := LimitOutput(raw, "read", ResolveOutputLimits(cfg), store); !strings.Contains(got, "artifact://1") || store.Get(1).Content != raw {
		t.Fatal(got)
	}
	cfg.ArtifactSpillThreshold = -1
	LimitOutput(raw, "read", ResolveOutputLimits(cfg), store)
	cfg.ArtifactSpillThreshold = 0
	cfg.Disabled = true
	if got := LimitOutput(raw, "read", ResolveOutputLimits(cfg), store); got != raw {
		t.Fatal(got)
	}
	if got := LimitOutput("\x1b[31mred\x1b[0m", "bash", ResolveOutputLimits(types.ToolOutputLimitsConfig{}), store); got != "red" {
		t.Fatal(got)
	}
	if store.Count() != 1 {
		t.Fatal("unexpected spill")
	}
}

func TestSpillStreamAndUnicode(t *testing.T) {
	store := NewArtifactStoreIn(t.TempDir())
	defer store.Close()
	stream := spillStream{store: store}
	stream.write([]byte("λ"))
	stream.write([]byte("end"))
	if !strings.Contains(stream.finish("grep", OutputLimits{ArtifactSpillThreshold: 1}), "artifact://1") {
		t.Fatal("missing locator")
	}
	page, err := store.ReadSpill("artifact://1", 0, 1, "")
	if err != nil || !strings.HasSuffix(page, "\nλ") || !strings.Contains(page, "next offset 2") {
		t.Fatal(page, err)
	}
	if _, err := store.ReadSpill("artifact://1", 1, 1, ""); err == nil {
		t.Fatal("accepted offset inside rune")
	}
}
