//go:build windows

package subshell

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestParentProgram(t *testing.T) {
	if os.Getenv("ENVMGR_TEST_PARENT") == "1" {
		os.Stdout.WriteString("parent=" + parentProgram() + "\n")
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestParentProgram$")
	cmd.Env = append(os.Environ(), "ENVMGR_TEST_PARENT=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimPrefix(strings.TrimSpace(string(out)), "parent="); !strings.EqualFold(got, exe) {
		t.Errorf("parent %q, want %q", got, exe)
	}
}
