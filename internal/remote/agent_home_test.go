package remote

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// The uploaded inventory reads the applied hosts profile, the selection and the
// dotfiles from the agent's home folder, which is the store's.
func TestNewAgentSetsHomeDir(t *testing.T) {
	store := &profile.Store{Dir: t.TempDir()}
	a, err := NewAgent(&Binding{Addr: "127.0.0.1:1", Fingerprint: strings.Repeat("0", 64)}, store, nil)
	if err != nil {
		t.Fatalf("binding refused: %v", err)
	}
	if a.HomeDir != store.Dir {
		t.Errorf("HomeDir = %q, want %q", a.HomeDir, store.Dir)
	}
}
