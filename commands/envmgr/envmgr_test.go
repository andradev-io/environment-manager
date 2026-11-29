package envmgr

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
)

// The setup wizard is registered as `envmgr setup`.
func TestSetupIsRegistered(t *testing.T) {
	root := CreateCommand()
	c, _, err := root.Find([]string{"setup"})
	if err != nil || c == nil || c.Name() != "setup" {
		t.Fatalf("setup not found: %v %v", c, err)
	}
	for _, f := range []string{"plan", "step", "skip", "yes", "dotfiles", "dotfiles-dir", "link", "copy", "hook", "home", "allow-elevated"} {
		if c.Flags().Lookup(f) == nil {
			t.Errorf("setup has no --%s", f)
		}
	}
}

// A setup flag error reaches main as exit code 2.
func TestSetupFlagErrorIsExitCode2(t *testing.T) {
	t.Setenv("ENVMGR_HOME", filepath.Join(t.TempDir(), "em"))
	root := CreateCommand()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"setup", "--no-such-flag"})
	err := root.Execute()
	if code := exitcode.Code(err); code != exitcode.Refused {
		t.Fatalf("exit %d (%v), want 2", code, err)
	}
	if out.Len() != 0 {
		t.Errorf("stdout %q", out.String())
	}
}

// A bare `envmgr` without a terminal (scripts, eval, the hook) keeps its old
// behaviour: help, no question, no read of stdin, nothing written, even on a
// fresh machine.
func TestBareEnvmgrWithoutTerminalPrintsHelp(t *testing.T) {
	em := filepath.Join(t.TempDir(), "em")
	t.Setenv("ENVMGR_HOME", em)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close() // never written or closed before the end: a read would hang
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()

	root := CreateCommand()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(nil)
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("bare envmgr without a terminal blocked")
	}
	all := out.String() + errb.String()
	if strings.Contains(all, "New here?") {
		t.Errorf("offered the wizard without a terminal:\n%s", all)
	}
	if !strings.Contains(all, "envmgr") || !strings.Contains(all, "setup") {
		t.Errorf("no help (listing setup):\n%s", all)
	}
	if _, err := os.Stat(em); err == nil {
		t.Error("bare envmgr created ENVMGR_HOME")
	}
}
