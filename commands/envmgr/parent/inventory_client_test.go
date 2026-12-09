package parent

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// fakeInventoryClient stands in for the running hub's admin API: it serves
// the stored copies it holds and answers every relay with res and relayErr.
type fakeInventoryClient struct {
	stored   map[string]agent.InventoryResult
	getErr   error // Inventory's error when nothing is stored (default: a 404's)
	res      agent.Result
	relayErr error
	jobs     []agent.Job // every job relayed, in order
}

func (f *fakeInventoryClient) Inventory(name string) (agent.InventoryResult, error) {
	if inv, ok := f.stored[name]; ok {
		return inv, nil
	}
	if f.getErr != nil {
		return agent.InventoryResult{}, f.getErr
	}
	return agent.InventoryResult{}, fmt.Errorf("no inventory for agent %q", name)
}

func (f *fakeInventoryClient) Relay(name string, job agent.Job) (agent.Result, error) {
	f.jobs = append(f.jobs, job)
	return f.res, f.relayErr
}

// useInventoryClient makes the command reach c (or fail with err) instead
// of a running hub, until the test ends.
func useInventoryClient(t *testing.T, c inventoryClient, err error) {
	t.Helper()
	old := newInventoryClient
	t.Cleanup(func() { newInventoryClient = old })
	newInventoryClient = func() (inventoryClient, error) { return c, err }
}

func TestInventoryUsesTheStoredCopyWithoutARelay(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	live := childInventory("live-host")
	f := &fakeInventoryClient{stored: map[string]agent.InventoryResult{"kid": childInventory("stored-host")},
		res: agent.Result{OK: true, Inventory: &live}}
	useInventoryClient(t, f, nil)

	out, stderr, err := run(t, "parent", "inventory", "kid")
	if err != nil {
		t.Fatalf("inventory: %v (%s)", err, stderr)
	}
	wantInventoryTable(t, out, stderr, "stored-host")
	if len(f.jobs) != 0 {
		t.Errorf("relayed %v although the hub had a stored copy", f.jobs)
	}
}

// The live answer's note says why the stored copy was not shown: "no stored
// inventory" for the hub's 404 (and when the hub could not be asked), "could
// not be read" for its 500, which the admin client returns as an
// *agent.APIError (C10 L3).
func TestInventoryRelaysOnceAndShowsTheLiveAnswer(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, tc := range []struct {
		getErr error
		note   string
	}{
		{nil, liveNote("kid")},
		{&agent.APIError{Status: http.StatusInternalServerError, Message: "internal error"}, readFailedNote("kid")},
		{agent.ErrHubNotRunning, liveNote("kid")},
	} {
		getErr := tc.getErr
		live := childInventory("live-host")
		f := &fakeInventoryClient{getErr: getErr, res: agent.Result{OK: true, Inventory: &live}}
		useInventoryClient(t, f, nil)

		out, stderr, err := run(t, "parent", "inventory", "kid")
		if err != nil {
			t.Fatalf("stored copy error %v: %v (%s)", getErr, err, stderr)
		}
		wantInventoryTable(t, out, stderr, "live-host")
		if !strings.HasPrefix(stderr, tc.note) {
			t.Errorf("stored copy error %v: the table does not say why it is the live answer: %q, want %q first", getErr, stderr, tc.note)
		}
		if len(f.jobs) != 1 || f.jobs[0].Op != agent.OpInventory || f.jobs[0].Validate() != nil {
			t.Errorf("stored copy error %v: relayed %+v, want one valid inventory job", getErr, f.jobs)
		}
	}
}

// With --json stdout holds the inventory alone. A live answer carries the
// same note on stderr as the table, so a script can tell it from a stored
// copy, which writes nothing on stderr.
func TestInventoryJSONNotesALiveAnswerOnStderr(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	live := childInventory("live-host")
	stored := childInventory("stored-host")
	answer := agent.Result{OK: true, Inventory: &live}
	for _, tc := range []struct {
		name   string
		f      *fakeInventoryClient
		want   agent.InventoryResult
		stderr string
		relays int
	}{
		{"stored copy", &fakeInventoryClient{stored: map[string]agent.InventoryResult{"kid": stored}, res: answer}, stored, "", 0},
		{"live answer", &fakeInventoryClient{res: answer}, live, liveNote("kid"), 1},
		{"live answer after a failed read", &fakeInventoryClient{getErr: &agent.APIError{Status: http.StatusInternalServerError, Message: "internal error"}, res: answer}, live, readFailedNote("kid"), 1},
	} {
		useInventoryClient(t, tc.f, nil)
		js, stderr, err := run(t, "parent", "inventory", "kid", "--json")
		if err != nil {
			t.Fatalf("%s: %v (%s)", tc.name, err, stderr)
		}
		wantInventoryJSON(t, js, tc.want)
		if stderr != tc.stderr {
			t.Errorf("%s: stderr %q, want %q", tc.name, stderr, tc.stderr)
		}
		if len(tc.f.jobs) != tc.relays {
			t.Errorf("%s: relayed %+v, want %d relays", tc.name, tc.f.jobs, tc.relays)
		}
	}
}

// An answer that is not an inventory is an error naming the child; the
// child's own text cannot break the line or drive the terminal.
func TestInventoryReportsAChildThatGaveNoInventory(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, tc := range []struct {
		res  agent.Result
		want string
	}{
		{agent.Result{Code: agent.CodeNotGranted, Error: "inventory was not granted to this parent"}, "kid: inventory was not granted to this parent"},
		{agent.Result{Error: "collection failed\x1b[2J\nkid: forged line"}, "kid: collection failed"},
		{agent.Result{OK: true}, "kid: the child answered without an inventory"},
	} {
		f := &fakeInventoryClient{res: tc.res}
		useInventoryClient(t, f, nil)
		out, _, err := run(t, "parent", "inventory", "kid")
		if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("answer %+v: error %v, want %q first", tc.res, err, tc.want)
			continue
		}
		if strings.Contains(err.Error(), "\n") || inert(err.Error()) != nil {
			t.Errorf("answer %+v: the child's text reaches the terminal raw: %q", tc.res, err)
		}
		if out != "" {
			t.Errorf("answer %+v: stdout %q", tc.res, out)
		}
	}
}

// The unknown_operation code alone gives the update hint, without a failure.
func TestInventoryHintsAtAnUpdateForUnknownOperation(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	f := &fakeInventoryClient{res: agent.Result{Code: agent.CodeUnknownOperation, Error: "this agent runs an older envmgr version that does not support this operation; update envmgr on that machine"}}
	useInventoryClient(t, f, nil)
	for _, args := range [][]string{{"parent", "inventory", "kid"}, {"parent", "inventory", "kid", "--json"}} {
		out, stderr, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if stderr != "agent \"kid\" runs an older envmgr version; run 'envmgr update' on that machine to enable inventory\n" {
			t.Errorf("%v: stderr %q, want the update hint alone", args, stderr)
		}
		if out != "" {
			t.Errorf("%v: stdout %q, want nothing", args, out)
		}
	}
}

// No running hub is said in one way, whether the admin API cannot be read
// at all or goes away before the relay; other relay errors name the child.
func TestInventoryWithoutAHub(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	const down = "the parent hub is not running; start it with `envmgr parent serve`"

	useInventoryClient(t, nil, agent.ErrHubNotRunning)
	if _, _, err := run(t, "parent", "inventory", "kid"); err == nil || err.Error() != down {
		t.Errorf("no admin API: %v, want %q", err, down)
	}

	useInventoryClient(t, &fakeInventoryClient{getErr: agent.ErrHubNotRunning, relayErr: agent.ErrHubNotRunning}, nil)
	if _, _, err := run(t, "parent", "inventory", "kid"); err == nil || err.Error() != down {
		t.Errorf("hub gone before the relay: %v, want %q", err, down)
	}

	useInventoryClient(t, &fakeInventoryClient{relayErr: errors.New("agent is offline")}, nil)
	if _, _, err := run(t, "parent", "inventory", "kid"); err == nil || err.Error() != "kid: agent is offline" {
		t.Errorf("offline child: %v", err)
	}

	broken := errors.New("admin.json: unexpected end of JSON input")
	useInventoryClient(t, nil, broken)
	if _, _, err := run(t, "parent", "inventory", "kid"); !errors.Is(err, broken) {
		t.Errorf("unreadable admin.json: %v, want it as it is", err)
	}
}
