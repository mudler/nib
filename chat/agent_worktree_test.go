package chat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func worktreeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOutput(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func worktreeRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	dir := filepath.Join(t.TempDir(), "parent's repo")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	worktreeGit(t, dir, "init", "-q")
	worktreeGit(t, dir, "config", "user.name", "test")
	worktreeGit(t, dir, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "sub", "tracked"), []byte("base"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored\n"), 0644); err != nil {
		t.Fatal(err)
	}
	worktreeGit(t, dir, "add", ".")
	worktreeGit(t, dir, "commit", "-qm", "base")
	return dir
}

func TestAgentWorktrees(t *testing.T) {
	dir := filepath.Join(worktreeRepo(t), "sub")
	if err := os.WriteFile(filepath.Join(dir, "tracked"), []byte("parent"), 0644); err != nil {
		t.Fatal(err)
	}
	var trees agentWorktrees
	spawn := func(id string) agentWorktree {
		t.Helper()
		tree, err := trees.add(context.Background(), id, dir)
		if err != nil {
			t.Fatal(err)
		}
		if tree.dir != filepath.Join(tree.root, "sub") || tree != trees.get(id) {
			t.Fatalf("wrong child directory: %+v", tree)
		}
		return tree
	}
	clean := spawn("clean")
	dirty := spawn("dirty")
	committed := spawn("committed")
	ignored := spawn("ignored")
	for _, tool := range []string{"bash", "bash_background"} {
		args := map[string]any{"script": "cat tracked && printf child > new"}
		dirty.resolve(tool, args)
		cmd := exec.Command("sh", "-c", args["script"].(string))
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "base" {
			t.Fatalf("child shell: %s (%v)", out, err)
		}
	}
	for _, tool := range []string{"read", "edit", "write", "glob", "grep", "repo_map"} {
		args := map[string]any{"path": "new"}
		dirty.resolve(tool, args)
		if args["path"] != filepath.Join(dirty.dir, "new") {
			t.Errorf("%s path = %v", tool, args["path"])
		}
	}
	for _, path := range []string{dir, clean.dir} {
		if _, err := os.Stat(filepath.Join(path, "new")); !os.IsNotExist(err) {
			t.Fatalf("child changes leaked into %s", path)
		}
	}
	worktreeGit(t, committed.dir, "commit", "--allow-empty", "-qm", "child")
	if err := os.WriteFile(filepath.Join(ignored.dir, "ignored"), []byte("output"), 0644); err != nil {
		t.Fatal(err)
	}
	trees.close(true)
	if _, err := os.Stat(clean.root); !os.IsNotExist(err) {
		t.Fatalf("clean checkout still exists: %v", err)
	}
	list := worktreeGit(t, dir, "worktree", "list", "--porcelain")
	for _, tree := range []agentWorktree{dirty, committed, ignored} {
		if !strings.Contains(list, tree.root) {
			t.Errorf("lost checkout %s", tree.root)
		}
	}
}

func TestAgentWorktreeFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	var trees agentWorktrees
	if tree, err := trees.add(context.Background(), "child", dir); err == nil || tree.dir != "" {
		t.Fatalf("unexpected worktree %v, error %v", tree, err)
	}
	args := map[string]any{"script": "pwd"}
	trees.get("child").resolve("bash", args)
	if args["script"] != "pwd" {
		t.Fatal("fallback changed the command")
	}
}

func TestAgentWorktreesConcurrent(t *testing.T) {
	dir := worktreeRepo(t)
	var trees agentWorktrees
	type result struct {
		id   string
		tree agentWorktree
		err  error
	}
	results := make(chan result, 2)
	for _, id := range []string{"one", "two"} {
		go func() {
			tree, err := trees.add(context.Background(), id, dir)
			results <- result{id, tree, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.tree.root == b.tree.root {
		t.Fatalf("concurrent spawns: %+v, %+v", a, b)
	}
	trees.close(false)
	for _, r := range []result{a, b} {
		if _, err := os.Stat(r.tree.root); err != nil || trees.get(r.id) != r.tree {
			t.Errorf("lost live checkout for %s: %v", r.id, err)
		}
	}
}
