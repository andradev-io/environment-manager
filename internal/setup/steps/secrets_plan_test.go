package steps

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/andradev-io/environment-manager/internal/setup"
)

// --plan must not run a gopass that has no configuration yet (gopass creates
// its folders when asked anything).
func TestSecretsPlanLeavesUnconfiguredGopassAlone(t *testing.T) {
	f := newFixture(t)
	// Start from a gopass that was never set up.
	if err := os.RemoveAll(filepath.Join(f.home, ".config", "gopass")); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(f.root, "bin")
	name := "gopass"
	if runtime.GOOS == "windows" {
		name = "gopass.exe"
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("never run"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.env.Secrets.Environ = []string{"PATH=" + bin, "HOME=" + f.home, "USERPROFILE=" + f.home}
	f.env.PlanOnly = true
	step := &Secrets{}

	detect := func() setup.Status {
		t.Helper()
		st, err := step.Detect(context.Background(), &f.env)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := detect(); st.State != setup.StateNotApplicable {
		t.Errorf("no references: state = %v (%s)", st.State, st.Summary)
	}
	addRef(t, f, "dev", "DB", "work/db")
	if st := detect(); st.State != setup.StateUnknown {
		t.Errorf("references: state = %v (%s)", st.State, st.Summary)
	}
	if probes, _ := f.gopass.counts(); probes != 0 {
		t.Fatalf("gopass was probed %d times", probes)
	}

	config := filepath.Join(f.home, ".config", "gopass")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "config"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	detect()
	if probes, _ := f.gopass.counts(); probes != 1 {
		t.Errorf("configured gopass probed %d times, want 1", probes)
	}
}
