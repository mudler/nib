package chat

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Keep the checkout through completion: send_agent_message can resume the same
// agent, and the parent may still be reviewing or integrating its work.
type agentWorktree struct {
	root, dir, base string
}

type agentWorktrees struct {
	mu     sync.Mutex
	byID   map[string]agentWorktree
	closed bool
}

func (trees *agentWorktrees) get(id string) agentWorktree {
	trees.mu.Lock()
	defer trees.mu.Unlock()
	return trees.byID[id]
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

func (trees *agentWorktrees) add(ctx context.Context, id, dir string) (agentWorktree, error) {
	inside, err := gitOutput(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || inside != "true" {
		return agentWorktree{}, fmt.Errorf("Git working tree unavailable")
	}
	common, err := gitOutput(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || !filepath.IsAbs(common) {
		return agentWorktree{}, fmt.Errorf("cannot locate Git directory")
	}
	base, err := gitOutput(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return agentWorktree{}, fmt.Errorf("no committed HEAD")
	}
	prefix, err := gitOutput(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return agentWorktree{}, err
	}
	// Keep checkouts outside tracked files, even for linked worktrees.
	root, err := os.MkdirTemp(common, "nib-agent-")
	if err != nil {
		return agentWorktree{}, err
	}
	if _, err := gitOutput(ctx, dir, "worktree", "add", "--detach", root, base); err != nil {
		_ = os.Remove(root) // only if still empty
		return agentWorktree{}, fmt.Errorf("git worktree add: %w", err)
	}
	tree := agentWorktree{root: root, dir: filepath.Join(root, prefix), base: base}
	if info, err := os.Stat(tree.dir); err != nil || !info.IsDir() {
		// The parent may be in an untracked subdirectory.
		tree.dir = root
	}
	trees.mu.Lock()
	defer trees.mu.Unlock()
	if trees.closed {
		tree.removeIfClean(context.Background())
		return agentWorktree{}, fmt.Errorf("session closed")
	}
	if trees.byID == nil {
		trees.byID = make(map[string]agentWorktree)
	}
	trees.byID[id] = tree
	return tree, nil
}

func (trees *agentWorktrees) close(idle bool) {
	trees.mu.Lock()
	trees.closed = true
	entries := trees.byID
	trees.mu.Unlock()
	if idle {
		for _, tree := range entries {
			tree.removeIfClean(context.Background())
		}
	}
}

// A clean status alone could hide detached commits or ignored build products.
// On any uncertainty leave the checkout registered for manual inspection.
func (tree agentWorktree) removeIfClean(ctx context.Context) {
	head, err := gitOutput(ctx, tree.root, "rev-parse", "HEAD")
	if err != nil || head != tree.base {
		return
	}
	_, err = gitOutput(ctx, tree.root, "symbolic-ref", "-q", "HEAD")
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		return
	}
	status, err := gitOutput(ctx, tree.root, "status", "--porcelain", "--untracked-files=all", "--ignored", "--ignore-submodules=none")
	if err == nil && status == "" {
		_, _ = gitOutput(ctx, tree.root, "worktree", "remove", tree.root)
	}
}

// Cogito gives the approval callback a private execution copy. Resolve it
// before policy checks so the approver sees the command and paths that run.
// The MCP sessions themselves are shared, including by resumed agents.
func (tree agentWorktree) resolve(name string, args map[string]any) {
	if tree.dir == "" || args == nil {
		return
	}
	key := "path"
	switch name {
	case "bash", "bash_background":
		if script, ok := args["script"].(string); ok {
			quoted := "'" + strings.ReplaceAll(tree.dir, "'", "'\\''") + "'"
			args["script"] = "cd " + quoted + " || exit 1\n" + script
		}
		return
	case "lsp":
		key = "file"
	case "glob", "grep", "repo_map", "tree", "ast_grep":
		if args[key] == nil || args[key] == "" {
			args[key] = "."
		}
	case "read", "write", "edit", "index", "read_image", "read_video", "transcribe_audio":
	default:
		return
	}
	if p, ok := args[key].(string); ok && p != "" && !filepath.IsAbs(p) && !strings.HasPrefix(p, "artifact://") {
		args[key] = filepath.Join(tree.dir, p)
	}
}
