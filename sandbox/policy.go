// Package sandbox builds commands with an explicit OS filesystem policy.
// Callers remain responsible for approval, cancellation and output handling.
package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Mode is the host filesystem access granted to a command and its children.
type Mode string

// Policy limits a command and its descendants to the selected workspace.
// An empty Dir means the current directory. Mode must be explicit.
type Policy struct {
	Mode Mode
	Dir  string
}

const (
	ReadOnly       Mode = "read-only"
	WorkspaceWrite Mode = "workspace-write"
	Full           Mode = "full"
)

// Parse rejects unknown modes, including the empty string.
func Parse(s string) (Mode, error) {
	switch p := Mode(s); p {
	case ReadOnly, WorkspaceWrite, Full:
		return p, nil
	default:
		return "", fmt.Errorf("unknown sandbox mode %q (want read-only, workspace-write or full)", s)
	}
}

// Report describes the observed enforcement for a command.
// A failed launcher never falls back to running the payload directly.
type Report struct {
	Mode        Mode   `json:"mode"`
	Enforcement string `json:"enforcement"`
}

// Report returns full enforcement only once the launcher and command
// have succeeded. Running jobs and unsuccessful exits are conservatively
// partial because a launcher failure can look like a payload failure.
func (p Mode) Report(success bool) Report {
	if p == Full {
		return Report{p, "none"}
	}
	if success && (p == ReadOnly || p == WorkspaceWrite) {
		return Report{p, "full"}
	}
	return Report{p, "partial"}
}

// CommandContext prepares a command in Dir (empty means the current directory).
// As with exec.CommandContext, check both the launch error and the exit status.
// Bubblewrap setup errors are reported on stderr and produce a nonzero exit.
func (p Policy) CommandContext(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	if _, err := Parse(string(p.Mode)); err != nil {
		return nil, err
	}
	if p.Mode == Full {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = p.Dir
		return cmd, nil
	}
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("sandbox %s requires Linux and bubblewrap", p.Mode)
	}
	// Never allow a workspace-controlled PATH to choose the sandbox launcher.
	const launcher = "/usr/bin/bwrap"
	if _, err := exec.LookPath(launcher); err != nil {
		return nil, fmt.Errorf("sandbox %s requires bubblewrap: %w", p.Mode, err)
	}
	root, err := filepath.Abs(p.Dir)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	flags, err := p.bubblewrap(root)
	if err != nil {
		return nil, err
	}
	flags = append(flags, "--", name)
	cmd := exec.CommandContext(ctx, launcher, append(flags, args...)...)
	cmd.Dir = root
	return cmd, nil
}

func (p Policy) bubblewrap(root string) ([]string, error) {
	// Keep system programs and libraries available without mounting home
	// directories, host sockets, temporary files or devices into the sandbox.
	flags := []string{"--die-with-parent", "--new-session", "--unshare-all", "--unshare-user", "--cap-drop", "ALL",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--setenv", "TMPDIR", "/tmp"}
	for _, path := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc"} {
		flags = append(flags, "--ro-bind-try", path, path)
	}
	for _, path := range []string{"/dev", "/proc", "/sys"} {
		if root == path || strings.HasPrefix(root, path+"/") {
			return nil, fmt.Errorf("unsafe sandbox workspace %q", root)
		}
	}
	if root == "/" || root == "/tmp" {
		return nil, fmt.Errorf("choose a project directory as the sandbox workspace, got %q", root)
	}
	bind := "--ro-bind"
	if p.Mode == WorkspaceWrite {
		// A recursive writable bind would also grant access through any nested
		// mounts, including bind mounts sourced outside the workspace.
		data, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil {
			return nil, fmt.Errorf("inspect workspace mounts: %w", err)
		}
		if err := checkMounts(root, string(data)); err != nil {
			return nil, err
		}
		bind = "--bind"
	}
	return append(flags, bind, root, root, "--chdir", root), nil
}

func checkMounts(root, mounts string) error {
	escape := strings.NewReplacer("\\", `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`)
	prefix := escape.Replace(root) + "/"
	for line := range strings.Lines(mounts) {
		fields := strings.SplitN(line, " ", 6)
		if len(fields) < 6 {
			return fmt.Errorf("invalid mountinfo")
		}
		if strings.HasPrefix(fields[4], prefix) {
			return fmt.Errorf("workspace contains nested mount %q", fields[4])
		}
	}
	return nil
}
