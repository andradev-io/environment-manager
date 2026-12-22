package synccmd_test

import (
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// setRevision marks this shell as having applied the stored profile as it is now.
func setRevision(t *testing.T, name string) {
	t.Helper()
	st := &profile.Store{Dir: os.Getenv("ENVMGR_HOME")}
	p, err := st.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVMGR_REV", p.Revision())
}

// activeShell is a shell that applied "dev" (URL=devdev), with "dev" also
// being the machine-wide selection.
func activeShell(t *testing.T, pinned bool) *profile.Store {
	t.Helper()
	setupSecretSelection(t)
	st := &profile.Store{Dir: os.Getenv("ENVMGR_HOME")}
	if _, _, err := execute("select", "dev"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVMGR_PREV_URL", "orig")
	setRevision(t, "dev")
	if pinned {
		t.Setenv("ENVMGR_PINNED", "1")
	}
	return st
}

func TestSyncRefreshesAChangedActiveProfile(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		name := map[bool]string{false: "following", true: "pinned"}[pinned]
		t.Run(name, func(t *testing.T) {
			st := activeShell(t, pinned)
			if pinned { // the selection is another profile: irrelevant here
				if _, _, err := execute("select", "prod"); err != nil {
					t.Fatal(err)
				}
			}
			if out, errOut, err := execute("sync", "--shell", "bash"); err != nil || out != "" || errOut != "" {
				t.Fatalf("unchanged: %q %q %v", out, errOut, err)
			}
			if err := st.SetVar("dev", "NEW", "n1"); err != nil {
				t.Fatal(err)
			}
			if err := st.SetVar("dev", "URL", "changed"); err != nil {
				t.Fatal(err)
			}
			out, errOut, err := execute("sync", "--shell", "bash")
			if err != nil {
				t.Fatal(err)
			}
			pin := "unset ENVMGR_PINNED\n"
			if pinned {
				pin = "export ENVMGR_PINNED='1'\n"
			}
			// The value from before activation stays the backup.
			for _, want := range []string{"export URL='changed'\n", "export NEW='n1'\n", "export ENVMGR_PREV_URL='orig'\n", "export ENVMGR_REV='", pin} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			if !strings.Contains(errOut, `refreshed profile "dev"`) {
				t.Errorf("stderr %q", errOut)
			}
		})
	}
}

func TestSyncRefreshRemovesAVariable(t *testing.T) {
	st := activeShell(t, false)
	if err := st.UnsetVar("dev", "URL"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export URL='orig'\n") || !strings.Contains(out, "unset ENVMGR_VARS\n") || strings.Contains(out, "devdev") {
		t.Fatalf("%q %v", out, err)
	}
}

// A shell activated by an older envmgr has no ENVMGR_REV: applied once more.
func TestSyncRefreshesAShellWithoutARevision(t *testing.T) {
	activeShell(t, false)
	os.Unsetenv("ENVMGR_REV")
	out, _, err := execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export ENVMGR_REV='") {
		t.Fatalf("%q %v", out, err)
	}
}

// Secrets are read again only when the stored profile changed, and a refresh
// that cannot read them keeps the values and says how to retry.
func TestSyncRefreshReadsSecretsOnlyWhenTheProfileChanged(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(map[bool]string{false: "following", true: "pinned"}[pinned], func(t *testing.T) {
			setupSecretSelection(t)
			t.Setenv("ENVMGR_HOOK_RESOLVE", "off")
			t.Setenv("ENVMGR_PROFILE", "prod")
			setRevision(t, "prod")
			retry := "envmgr follow"
			if pinned {
				t.Setenv("ENVMGR_PINNED", "1")
				retry = "envmgr use prod"
			}
			if out, errOut, err := execute("sync", "--shell", "bash"); err != nil || out != "" || errOut != "" {
				t.Fatalf("unchanged: %q %q %v", out, errOut, err)
			}
			st := &profile.Store{Dir: os.Getenv("ENVMGR_HOME")}
			if err := st.SetVar("prod", "URL", "new"); err != nil {
				t.Fatal(err)
			}
			out, _, err := execute("sync", "--shell", "bash")
			if out != "" || err == nil || !strings.Contains(err.Error(), `profile "prod" NOT refreshed`) || !strings.Contains(err.Error(), retry) {
				t.Fatalf("%q %v", out, err)
			}
		})
	}
}
