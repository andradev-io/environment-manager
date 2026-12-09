package parent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// A revoke that took effect while the machine's tags could not be dropped is
// a success with a warning (exit 0), not an error: the credential stops
// working either way.
func TestRevokeWithLeftoverRecordsWarns(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	st := agent.NewHubState(dir)
	inv, _, err := st.CreateInvite("kid", agent.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Enroll(inv, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tags.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := run(t, "parent", "revoke", "kid")
	if err != nil {
		t.Fatalf("revoke with a broken tags file failed: %v (%s)", err, stderr)
	}
	if !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, `revoked "kid"`) {
		t.Fatalf("stderr %q", stderr)
	}
	if _, err := st.Agent("kid"); !errors.Is(err, agent.ErrAgentNotFound) {
		t.Fatalf("agent still enrolled: %v", err)
	}
}
