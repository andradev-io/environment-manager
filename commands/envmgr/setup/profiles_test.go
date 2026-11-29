package setup

import (
	"os"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// TestMain replaces the OS credential store with go-keyring's in-memory
// mock: the command tests inject their own key lookup and save, and this
// makes sure no forgotten path reaches the real store.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// The command wires the real hidden reader on the run's line reader. On a
// pipe it cannot hide input, so it reads nothing: the config-server source
// is still saved and the run ends "needs a person" with the login command.
func TestAttendedProfilesKeyNeedsAPersonOnAPipe(t *testing.T) {
	f := newFixture(t)
	f.terminal = true
	in := f.pipe("2\nremote\nhttps://config.example.invalid\nbilling/dev\nd\ny\n")
	res := f.run(in, "--step", "profiles")
	res.want(t, exitcode.NeedsPerson)
	if !strings.Contains(res.stderr, "envmgr config login billing/dev --server https://config.example.invalid") {
		t.Errorf("no login command:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "(input hidden)") {
		t.Errorf("the hidden prompt was shown on a pipe:\n%s", res.stderr)
	}
	if len(f.saved) != 0 {
		t.Errorf("a key was saved: %d", len(f.saved))
	}
	p, err := (&profile.Store{Dir: f.em}).Get("remote")
	if err != nil || p.Source == nil || p.Source.App != "billing" {
		t.Fatalf("%+v %v", p, err)
	}
	if res.stdout != "" {
		t.Errorf("stdout %q", res.stdout)
	}
}

// An attended profile with a variable through the command: saved, the value
// never printed, the activation line shown.
func TestAttendedProfilesCreateThroughTheCommand(t *testing.T) {
	const value = "value-not-to-print-77"
	f := newFixture(t)
	f.terminal = true
	res := f.run(f.pipe("1\ndev\nAPI_URL\n"+value+"\nd\ny\n"), "--step", "profiles")
	res.want(t, exitcode.OK)
	p, err := (&profile.Store{Dir: f.em}).Get("dev")
	if err != nil || p.Vars["API_URL"] != value {
		t.Fatalf("%+v %v", p, err)
	}
	if strings.Contains(res.stderr, value) {
		t.Errorf("the value was printed:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "envmgr use dev") {
		t.Errorf("no activation line:\n%s", res.stderr)
	}
}

// --yes creates no profile and asks nothing; --plan neither.
func TestUnattendedProfilesCreateNothing(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{{"--yes", "--step", "profiles"}, {"--plan", "--step", "profiles"}} {
		res := f.run(nil, args...)
		res.want(t, exitcode.OK)
		if !strings.Contains(res.stderr+res.stdout, "creates no profile") {
			t.Errorf("%v:\n%s%s", args, res.stdout, res.stderr)
		}
	}
	if names, _ := (&profile.Store{Dir: f.em}).List(); len(names) != 0 {
		t.Errorf("profiles %v", names)
	}
}
