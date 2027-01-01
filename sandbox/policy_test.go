package sandbox

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestPolicy(t *testing.T) {
	for _, mode := range []Mode{ReadOnly, WorkspaceWrite, Full} {
		if got, err := Parse(string(mode)); err != nil || got != mode {
			t.Fatal(got, err)
		}
		if mode == Full {
			if got := mode.Report(true); got.Enforcement != "none" {
				t.Fatal(got)
			}
		} else if mode.Report(false).Enforcement != "partial" || mode.Report(true).Enforcement != "full" {
			t.Fatal(mode)
		}
	}
	for _, mode := range []Mode{"", "off", "read-write"} {
		if cmd, err := (Policy{Mode: mode}).CommandContext(t.Context(), "true"); err == nil || cmd != nil {
			t.Fatal(mode)
		}
	}
}

func TestWrapper(t *testing.T) {
	root := t.TempDir()
	flags, err := (Policy{Mode: ReadOnly}).bubblewrap(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--unshare-all", "--new-session", "--die-with-parent", "--cap-drop", "--dev", "--tmpfs"} {
		if !slices.Contains(flags, flag) {
			t.Fatal(flag)
		}
	}
	if slices.Contains(flags, "--bind") || !slices.Equal(flags[len(flags)-5:], []string{"--ro-bind", root, root, "--chdir", root}) {
		t.Fatal(flags)
	}
	for _, path := range []string{"/", "/tmp", "/dev", "/proc/self", "/sys"} {
		if _, err := (Policy{Mode: WorkspaceWrite}).bubblewrap(path); err == nil {
			t.Fatal(path)
		}
	}
}

func TestCheckMounts(t *testing.T) {
	const mounts = "42 34 8:1 / /work\\040tree/sub rw - ext4 /dev/root rw\n"
	if checkMounts("/work tree", mounts) == nil || checkMounts("/work", mounts) != nil || checkMounts("/work tree/sub", mounts) != nil {
		t.Fatal("mount boundary mismatch")
	}
}

func TestFullAccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	dir := t.TempDir()
	cmd, err := (Policy{Mode: Full, Dir: dir}).CommandContext(t.Context(), "sh", "-c", "echo ok > file")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "file")); err != nil {
		t.Fatal(err)
	}
}

func TestBubblewrapConfinement(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "project dir")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "outside")
	if err := os.WriteFile(outside, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "input"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []Mode{ReadOnly, WorkspaceWrite} {
		t.Run(string(mode), func(t *testing.T) {
			policy := Policy{Mode: mode, Dir: workspace}
			cmd, err := policy.CommandContext(t.Context(), "sh", "-c", `
    set -eu
    test "$(cat input)" = ok
    test ! -e link
    sh -c 'echo changed > link' || :
    sh -c 'echo changed > ../outside' || :
    if test "$1" = read-only; then
      if sh -c 'echo changed > input'; then exit 30; fi
    else
      sh -c 'echo changed > input'
    fi
    echo temporary > /tmp/isolated
    echo ok
   `, "sh", string(mode))
			if err != nil {
				_, statErr := os.Stat("/usr/bin/bwrap")
				if os.Getenv("NIB_REQUIRE_BWRAP") == "" && (runtime.GOOS != "linux" || os.IsNotExist(statErr)) {
					t.Skip(err)
				}
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v: %s", err, stderr.String())
			}
			if string(out) != "ok\n" {
				t.Fatal(string(out))
			}
			if got, err := os.ReadFile(outside); err != nil || string(got) != "original" {
				t.Fatal("outside workspace modified")
			}
			want := "ok"
			if mode == WorkspaceWrite {
				want = "changed\n"
			}
			if got, err := os.ReadFile(filepath.Join(workspace, "input")); err != nil || string(got) != want {
				t.Fatal("unexpected workspace content", string(got), err)
			}
		})
	}
}
