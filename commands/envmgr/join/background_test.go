package join

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/spf13/cobra"
)

// join starts the agent in the background, except with --no-run, and says that
// the machine joined when the agent did not start.
func TestJoinStartsTheAgentInTheBackground(t *testing.T) {
	st := remote.NewHubState(filepath.Join(t.TempDir(), "parent"))
	rh, err := remote.StartHub(remote.HubConfig{State: st, Label: "hub"}, "127.0.0.1:0", remote.WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer rh.Close()
	old := startBackground
	defer func() { startBackground = old }()
	for name, tc := range map[string]struct {
		args    []string
		startup error
		starts  int
		wantErr string
	}{
		"default":    {starts: 1},
		"no-run":     {args: []string{"--no-run"}},
		"both flags": {args: []string{"--no-run", "--foreground"}, wantErr: "none of the others can be"},
		"it fails":   {startup: errors.New("blocked"), starts: 1, wantErr: "this machine joined, but it is not connected: blocked"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			starts := 0
			startBackground = func(*cobra.Command) error { starts++; return tc.startup }
			code, _, err := remote.CreateJoinCode(st, rh.Identity.Fingerprint, rh.PublicAddr, "", remote.RoleReadOnly, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			_, err = runErr(t, append([]string{"join", code, "--name", "box" + strings.ReplaceAll(name, " ", "")}, tc.args...)...)
			if (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %v, want %q", err, tc.wantErr)
			}
			if starts != tc.starts {
				t.Errorf("started %d times, want %d", starts, tc.starts)
			}
		})
	}
}
