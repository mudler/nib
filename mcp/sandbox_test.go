package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudler/nib/sandbox"
	"github.com/mudler/nib/types"
)

func TestSandboxShellJobs(t *testing.T) {
	t.Setenv("SHELL_CMD", "")
	dir := t.TempDir()
	jobs := NewShellJobsInDir(dir)
	if _, err := StartTransports(t.Context(), types.Config{Sandbox: "read-only"}, jobs, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := jobs.SetSandbox("unknown"); err == nil {
		t.Fatal("accepted unknown mode")
	}
	if !strings.Contains(jobs.SandboxStatus(""), "read-only") {
		t.Fatal("lost initial mode")
	}
	limits := NewOutputLimitsPolicy(types.ToolOutputLimitsConfig{})
	for _, foreground := range []bool{true, false} {
		j := jobs.mgr.launch(t.Context(), "echo unsafe > marker", foreground)
		waitJob(t, j)
		out := j.toOutput(j.script, limits, nil)
		if out.Success || out.Sandbox.Mode != sandbox.ReadOnly || out.Sandbox.Enforcement != "partial" {
			t.Fatalf("unexpected result %+v", out)
		}
		if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
			t.Fatal("sandbox failed open")
		}
		if os.Getenv("NIB_REQUIRE_BWRAP") != "" {
			read := jobs.mgr.launch(t.Context(), "echo working", foreground)
			waitJob(t, read)
			got := outputResult(read, 0, 0, limits, nil)
			if got.Sandbox.Enforcement != "full" || got.Stdout != "working\n" {
				t.Fatalf("read-only command failed: %+v", got)
			}
		}
	}
	if err := jobs.SetSandbox("full"); err != nil {
		t.Fatal(err)
	}
	j := jobs.mgr.launch(t.Context(), "echo ok > marker", false)
	if err := jobs.SetSandbox("workspace-write"); err != nil {
		t.Fatal(err)
	}
	waitJob(t, j)
	got := outputResult(j, 0, 0, limits, nil)
	if got.ExitCode != 0 || got.Sandbox.Mode != sandbox.Full || got.Sandbox.Enforcement != "none" {
		t.Fatalf("mode changed retroactively: %+v", got)
	}
}
