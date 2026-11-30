package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/internal/packages/gopassinstall"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// refuseInstaller fails the test if the tab's installer is ever used.
type refuseInstaller struct{ t *testing.T }

func (r refuseInstaller) Plan(context.Context) (secretcheck.InstallPlan, error) {
	r.t.Error("Plan was called")
	return secretcheck.InstallPlan{}, errors.New("refused")
}

func (r refuseInstaller) Command(context.Context) (*exec.Cmd, error) {
	r.t.Error("Command was called")
	return nil, errors.New("refused")
}

func swapInstaller(t *testing.T, f func() secretcheck.Installer) {
	t.Helper()
	old := gopassInstaller
	gopassInstaller = f
	t.Cleanup(func() { gopassInstaller = old })
}

// The tab gets an installer only when it has a terminal to hand over.
func TestSecretsInstallerNeedsTerminal(t *testing.T) {
	built := 0
	swapInstaller(t, func() secretcheck.Installer { built++; return refuseInstaller{t} })
	if got := secretsInstaller(nil); got != nil || built != 0 {
		t.Errorf("no terminal: %v (built %d)", got, built)
	}
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := secretsInstaller(f); got == nil || built != 1 {
		t.Errorf("terminal: %v (built %d)", got, built)
	}
}

// The real installer: building it starts nothing, and it runs nothing
// before a plan (Command refuses; no program is made, let alone started).
func TestDefaultInstallerRunsNothingBeforePlan(t *testing.T) {
	in := gopassInstaller()
	if in == nil {
		t.Skip("os.Executable is not known here")
	}
	cmd, err := in.Command(context.Background())
	if cmd != nil || !errors.Is(err, gopassinstall.ErrNoPlan) {
		t.Errorf("Command before Plan: %v %v", cmd, err)
	}
}

// Building the command and running it without a terminal (tests) never
// builds the installer, so no plan, query or program can come of it.
func TestBuildingTheCommandStartsNothing(t *testing.T) {
	setup(t)
	swapInstaller(t, func() secretcheck.Installer {
		t.Error("the installer was built without a terminal")
		return refuseInstaller{t}
	})
	if CreateCommand(nil, &cobra.Command{Use: "envmgr"}) == nil {
		t.Fatal("no command")
	}
	out, _, err := execute(t, "q", "tui", "--shell", "bash")
	if err != nil || out != "" {
		t.Errorf("err %v, stdout %q", err, out)
	}
}
