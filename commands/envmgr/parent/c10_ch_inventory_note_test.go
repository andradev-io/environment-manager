package parent

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// readFailedNote is the line the command writes on stderr, with the table
// and with --json alike, when it shows the child's live answer because the
// hub answered that it could not give the copy it keeps (its 500 when the
// file cannot be read): whether a copy exists is not known then.
func readFailedNote(child string) string {
	return "the hub's stored inventory for " + strconv.Quote(child) + " could not be read; this is the child's live answer\n"
}

// checkLiveNote runs `parent inventory <child>` with the table and with
// --json. Both must show the live inventory: the table with note as the
// first line on stderr, --json with the inventory alone on stdout and note
// alone on stderr; wrong (the other note's words) must appear in neither.
func checkLiveNote(t *testing.T, what, child string, live agent.InventoryResult, note, wrong string) {
	t.Helper()
	out, stderr, err := run(t, "parent", "inventory", child)
	if err != nil {
		t.Fatalf("%s: inventory: %v (%s)", what, err, stderr)
	}
	wantInventoryTable(t, out, stderr, live.System.Hostname)
	if !strings.HasPrefix(stderr, note) || strings.Contains(stderr, wrong) {
		t.Errorf("%s: table stderr %q, want it to start with %q", what, stderr, note)
	}
	js, stderr, err := run(t, "parent", "inventory", child, "--json")
	if err != nil {
		t.Fatalf("%s: inventory --json: %v (%s)", what, err, stderr)
	}
	wantInventoryJSON(t, js, live)
	if stderr != note {
		t.Errorf("%s: --json stderr %q, want %q alone", what, stderr, note)
	}
}

// TestC10InventoryNoteIsTrueInBothCases (C10 L3): the line that comes with a
// live answer says why the stored copy was not shown, and is true in both
// cases, against a real hub and its real admin client. A hub with no stored
// copy (its 404) gives "no stored inventory"; a hub that cannot read the
// file it keeps (its 500) gives "could not be read", never "no stored
// inventory". Both answers are the child's live inventory.
func TestC10InventoryNoteIsTrueInBothCases(t *testing.T) {
	startParentHub(t)
	live := childInventory("live-host")
	hostileChild(t, joinEvil(t), agent.Result{OK: true, Inventory: &live})
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}

	// Nothing stored: the hub answers 404.
	if _, err := os.Stat(filepath.Join(dir, "inventory.json")); !os.IsNotExist(err) {
		t.Fatalf("fixture: the hub already keeps an inventory file (%v)", err)
	}
	checkLiveNote(t, "nothing stored", "evil", live, liveNote("evil"), "could not be read")

	// The hub cannot read the file it keeps: it answers 500.
	if err := os.WriteFile(filepath.Join(dir, "inventory.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.NewHubState(dir).LoadInventory(); err == nil {
		t.Fatal("fixture: the broken inventory file reads")
	}
	checkLiveNote(t, "unreadable stored copy", "evil", live, readFailedNote("evil"), "no stored inventory")
}

// TestC10InventoryNoteFollowsTheHubsStatus (C10 L3): the note follows the
// status the hub answered the read of its stored copy with. Any error status
// but 404 (the hub's 500 when it cannot read its file, wrapped or not) gives
// "could not be read"; a 404, as the admin client's own error or as the
// status itself, gives "no stored inventory".
func TestC10InventoryNoteFollowsTheHubsStatus(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	live := childInventory("live-host")
	for _, tc := range []struct {
		name   string
		getErr error
		note   string
		wrong  string
	}{
		{"the hub's 500", &agent.APIError{Status: http.StatusInternalServerError, Message: "internal error"}, readFailedNote("kid"), "no stored inventory"},
		{"the hub's 500, wrapped", fmt.Errorf("stored copy: %w", &agent.APIError{Status: http.StatusInternalServerError}), readFailedNote("kid"), "no stored inventory"},
		{"a 503", &agent.APIError{Status: http.StatusServiceUnavailable}, readFailedNote("kid"), "no stored inventory"},
		{"the admin client's 404", fmt.Errorf("no inventory for agent %q", "kid"), liveNote("kid"), "could not be read"},
		{"a 404 status", &agent.APIError{Status: http.StatusNotFound, Message: `no inventory for agent "kid"`}, liveNote("kid"), "could not be read"},
	} {
		f := &fakeInventoryClient{getErr: tc.getErr, res: agent.Result{OK: true, Inventory: &live}}
		useInventoryClient(t, f, nil)
		checkLiveNote(t, tc.name, "kid", live, tc.note, tc.wrong)
		if len(f.jobs) != 2 || f.jobs[0].Op != agent.OpInventory || f.jobs[1].Op != agent.OpInventory {
			t.Errorf("%s: relayed %+v, want one inventory job per run", tc.name, f.jobs)
		}
	}
}
