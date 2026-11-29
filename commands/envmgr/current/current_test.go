package current

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// isolate gives the test its own ENVMGR_HOME (never the user's selection)
// and a shell with no envmgr state; it returns the store.
func isolate(t *testing.T) *profile.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	for _, k := range []string{"ENVMGR_PROFILE", "ENVMGR_VARS", "ENVMGR_PINNED"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	return &profile.Store{Dir: home}
}

func execute(args ...string) (string, error) {
	out, _, err := executeBoth(args...)
	return out, err
}

func executeBoth(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func TestCurrent(t *testing.T) {
	isolate(t)
	t.Setenv("ENVMGR_PROFILE", "dev")
	if out, err := execute("current"); err != nil || out != "dev\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	os.Unsetenv("ENVMGR_PROFILE")
	if out, err := execute("current"); err != nil || out != "" {
		t.Fatalf("none active: out=%q err=%v", out, err)
	}
}

func TestCurrentStatus(t *testing.T) {
	isolate(t)
	t.Setenv("ENVMGR_PROFILE", "dev")
	t.Setenv("ENVMGR_PINNED", "1")
	if out, errOut, err := executeBoth("current", "--status"); err != nil || out != "dev\n" || errOut != "(pinned)\n" {
		t.Fatalf("pinned: out=%q err=%q %v", out, errOut, err)
	}
	os.Unsetenv("ENVMGR_PINNED")
	if out, errOut, err := executeBoth("current", "--status"); err != nil || out != "dev\n" || errOut != "(following tray)\n" {
		t.Fatalf("following: out=%q err=%q %v", out, errOut, err)
	}
}

func selectProfile(t *testing.T, st *profile.Store, name string, sc selected.Scopes) {
	t.Helper()
	if err := st.SetVar(name, "URL", name); err != nil {
		t.Fatal(err)
	}
	if err := selected.For(st).SetScoped(name, sc); err != nil {
		t.Fatal(err)
	}
}

const prodNotApplied = "(following tray; selected \"prod\" is not applied here: run envmgr follow)\n"

// A following shell whose selection differs is told, on stderr only; stdout
// stays the bare name (or nothing) and the exit code 0.
func TestCurrentReportsASelectionNotAppliedHere(t *testing.T) {
	st := isolate(t)
	selectProfile(t, st, "prod", selected.Scopes{Env: true})
	t.Setenv("ENVMGR_PROFILE", "dev")
	if out, errOut, err := executeBoth("current", "--status"); err != nil || out != "dev\n" || errOut != prodNotApplied {
		t.Fatalf("mismatch: out=%q err=%q %v", out, errOut, err)
	}
	os.Unsetenv("ENVMGR_PROFILE")
	if out, errOut, err := executeBoth("current", "--status"); err != nil || out != "" || errOut != prodNotApplied {
		t.Fatalf("none active: out=%q err=%q %v", out, errOut, err)
	}
	// Applied: nothing more to say.
	t.Setenv("ENVMGR_PROFILE", "prod")
	if _, errOut, _ := executeBoth("current", "--status"); errOut != "(following tray)\n" {
		t.Fatalf("applied: %q", errOut)
	}
	// Pinned: the selection does not matter.
	t.Setenv("ENVMGR_PROFILE", "dev")
	t.Setenv("ENVMGR_PINNED", "1")
	if _, errOut, _ := executeBoth("current", "--status"); errOut != "(pinned)\n" {
		t.Fatalf("pinned: %q", errOut)
	}
}

// stderr is not a terminal here and --status is not given: nothing is said.
func TestCurrentWithoutStatusIsQuietWhenNotATerminal(t *testing.T) {
	st := isolate(t)
	selectProfile(t, st, "prod", selected.Scopes{Env: true})
	if out, errOut, err := executeBoth("current"); err != nil || out != "" || errOut != "" {
		t.Fatalf("out=%q err=%q %v", out, errOut, err)
	}
}

func TestCurrentIgnoresHostsOnlyMissingAndCorruptSelections(t *testing.T) {
	st := isolate(t)
	t.Setenv("ENVMGR_PROFILE", "dev")
	selectProfile(t, st, "prod", selected.Scopes{Hosts: true})
	if _, errOut, err := executeBoth("current", "--status"); err != nil || errOut != "(following tray)\n" {
		t.Fatalf("hosts only: %q %v", errOut, err)
	}

	selectProfile(t, st, "gone", selected.Scopes{Env: true})
	if err := st.Delete("gone"); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := executeBoth("current", "--status"); err != nil || errOut != "(following tray)\n" {
		t.Fatalf("deleted profile: %q %v", errOut, err)
	}

	if err := os.WriteFile(filepath.Join(st.Dir, selected.FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := executeBoth("current", "--status"); err != nil || out != "dev\n" || errOut != "(following tray)\n" {
		t.Fatalf("corrupt: out=%q err=%q %v", out, errOut, err)
	}
}
