package parent

import (
	"strings"
	"testing"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// recordingInventoryClient is a fakeInventoryClient that also records every
// name the stored copy was asked for.
type recordingInventoryClient struct {
	fakeInventoryClient
	asked []string
}

func (r *recordingInventoryClient) Inventory(name string) (agent.InventoryResult, error) {
	r.asked = append(r.asked, name)
	return r.fakeInventoryClient.Inventory(name)
}

// TestC10clInventoryRefusesAnInvalidAgentName: `parent inventory <agent>`
// checks the agent name with the rule every agent name follows
// (profile.ValidName, as invites and enrollment apply it) before it asks the
// hub, so a name such as "evil?x=1" never reaches the admin API's URL and
// never shows another machine's inventory under its own title. A valid name
// is asked as before.
func TestC10clInventoryRefusesAnInvalidAgentName(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	live := childInventory("live-host")
	for _, name := range []string{"evil?x=1", "evil#frag", "evil/", "ev il", "../evil", "-evil"} {
		f := &recordingInventoryClient{fakeInventoryClient: fakeInventoryClient{
			stored: map[string]agent.InventoryResult{"evil": childInventory("evil-host")},
			res:    agent.Result{OK: true, Inventory: &live},
		}}
		useInventoryClient(t, f, nil)
		// "--" keeps a name that starts with '-' from being read as a flag.
		for _, args := range [][]string{{"parent", "inventory", "--", name}, {"parent", "inventory", "--json", "--", name}} {
			out, stderr, err := run(t, args...)
			if err == nil || !strings.Contains(err.Error(), "invalid agent name") {
				t.Fatalf("%v: err %v, want an invalid agent name error", args, err)
			}
			if out != "" || strings.Contains(stderr, "evil-host") || strings.Contains(stderr, "live-host") {
				t.Fatalf("%v: printed an inventory: out %q, stderr %q", args, out, stderr)
			}
		}
		if len(f.asked) != 0 || len(f.jobs) != 0 {
			t.Fatalf("%q: the hub was asked %v and relayed %v", name, f.asked, f.jobs)
		}
	}

	f := &recordingInventoryClient{fakeInventoryClient: fakeInventoryClient{
		stored: map[string]agent.InventoryResult{"kid": childInventory("stored-host")},
	}}
	useInventoryClient(t, f, nil)
	out, stderr, err := run(t, "parent", "inventory", "kid")
	if err != nil {
		t.Fatalf("inventory kid: %v (%s)", err, stderr)
	}
	wantInventoryTable(t, out, stderr, "stored-host")
	if len(f.asked) != 1 || f.asked[0] != "kid" {
		t.Fatalf("asked %v, want [kid]", f.asked)
	}
}
