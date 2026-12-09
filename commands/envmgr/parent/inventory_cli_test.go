package parent

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// craftedProfile is a profile name a hostile child could answer: it tries to
// erase the line above it.
const craftedProfile = "x\x1b[1A\x1b[2Kgone"

// childInventory is an inventory a child could answer, with text that tries
// to retitle the admin's window, forge table rows and clear the screen.
func childInventory(host string) agent.InventoryResult {
	return agent.InventoryResult{
		System: agent.InventorySystem{OS: "linux", Arch: "amd64", Hostname: host, EnvmgrVer: "1.0.0\x1b]0;owned\x07",
			Shells: []agent.InventoryShell{{Kind: "bash", Path: "/bin/bash\n  Distro\tforged", HookInstalled: true}}},
		Profiles: []agent.InventoryProfile{
			{Name: "dev", VarNames: []string{"API_KEY", "API_URL"}, HostsEntryCount: 1},
			{Name: craftedProfile, VarNames: []string{"X"}},
		},
		Hosts:       &agent.InventoryHosts{HasManagedBlock: true, GroupCount: 2, AppliedProfile: "dev"},
		Hash:        "abc\x1b[2J",
		CollectedAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}
}

// sameJSON fails unless got and want encode to the same JSON.
func sameJSON(t *testing.T, what string, got, want any) {
	t.Helper()
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	w, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(g) != string(w) {
		t.Errorf("%s:\n got %s\nwant %s", what, g, w)
	}
}

// wantInventoryTable fails unless the table run printed shows inv's host and
// profiles, keeps the child's text inert on both streams and shows the
// crafted profile name quoted.
func wantInventoryTable(t *testing.T, out, stderr, host string) {
	t.Helper()
	for _, want := range []string{"SYSTEM", host, "PROFILES", "dev", strconv.Quote(craftedProfile), "Applied profile: dev"} {
		if !strings.Contains(out, want) {
			t.Errorf("inventory table does not show %q:\n%s", want, out)
		}
	}
	for name, text := range map[string]string{"stdout": out, "stderr": stderr} {
		if err := inert(text); err != nil {
			t.Errorf("inventory table %s is not inert: %v\n%s", name, err, text)
		}
	}
}

// Without a stored copy the command shows the inventory the child answered
// through the hub: the hub relays that answer but stores only the child's
// own uploads, so asking the hub for it again finds nothing.
func TestInventoryShowsTheLiveAnswerWithoutAStoredCopy(t *testing.T) {
	startParentHub(t)
	live := childInventory("live-host")
	hostileChild(t, joinEvil(t), agent.Result{OK: true, Inventory: &live})

	out, stderr, err := run(t, "parent", "inventory", "evil")
	if err != nil {
		t.Fatalf("inventory: %v (%s)", err, stderr)
	}
	wantInventoryTable(t, out, stderr, "live-host")
	if !strings.Contains(stderr, "live answer") {
		t.Errorf("the table does not say it is the child's live answer: %q", stderr)
	}

	js, stderr, err := run(t, "parent", "inventory", "evil", "--json")
	if err != nil {
		t.Fatalf("inventory --json: %v (%s)", err, stderr)
	}
	if err := inert(js); err != nil {
		t.Errorf("inventory --json is not inert: %v\n%s", err, js)
	}
	var got agent.InventoryResult
	if err := json.Unmarshal([]byte(js), &got); err != nil {
		t.Fatalf("inventory --json is not an inventory: %v\n%s", err, js)
	}
	sameJSON(t, "inventory --json", got, live)
	if stderr != "" {
		t.Errorf("inventory --json wrote to stderr: %q", stderr)
	}
}

// A stored copy wins over a live answer, and no relay is needed for it.
func TestInventoryPrefersTheStoredCopy(t *testing.T) {
	startParentHub(t)
	live := childInventory("live-host")
	hostileChild(t, joinEvil(t), agent.Result{OK: true, Inventory: &live})
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	stored := childInventory("stored-host")
	if err := agent.NewHubState(dir).SaveInventory("evil", stored); err != nil {
		t.Fatal(err)
	}

	out, stderr, err := run(t, "parent", "inventory", "evil")
	if err != nil {
		t.Fatalf("inventory: %v (%s)", err, stderr)
	}
	wantInventoryTable(t, out, stderr, "stored-host")
	if strings.Contains(out, "live-host") || strings.Contains(stderr, "live answer") {
		t.Errorf("the stored copy was not used:\n%s\n%s", out, stderr)
	}
	js := mustRun(t, "parent", "inventory", "evil", "--json")
	var got agent.InventoryResult
	if err := json.Unmarshal([]byte(js), &got); err != nil {
		t.Fatalf("inventory --json is not an inventory: %v\n%s", err, js)
	}
	sameJSON(t, "inventory --json", got, stored)
}

// A child that does not know the operation (an older envmgr) gets the
// update hint, which is information, not a failure; nothing goes to stdout.
func TestInventoryOfAnOlderChildPrintsTheUpdateHint(t *testing.T) {
	startParentHub(t)
	// What a child from before the inventory operation answers; the hub turns
	// it into the unknown_operation code.
	hostileChild(t, joinEvil(t), agent.Result{Error: `unknown operation "inventory"`})
	for _, args := range [][]string{{"parent", "inventory", "evil"}, {"parent", "inventory", "evil", "--json"}} {
		out, stderr, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v: %v (%s)", args, err, stderr)
		}
		if want := `agent "evil" runs an older envmgr version; run 'envmgr update' on that machine to enable inventory`; !strings.Contains(stderr, want) {
			t.Errorf("%v: stderr %q, want the update hint", args, stderr)
		}
		if out != "" {
			t.Errorf("%v: stdout %q, want nothing", args, out)
		}
	}
}
