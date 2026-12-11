package remote

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// storedRecords returns whether name has an entry in tags.json and in
// inventory.json as stored on disk (not filtered by enrollment).
func storedRecords(t *testing.T, st *HubState, name string) (tags, inventory bool) {
	t.Helper()
	allTags, err := st.readTags()
	if err != nil {
		t.Fatal(err)
	}
	allInv, err := st.readInventory()
	if err != nil {
		t.Fatal(err)
	}
	_, tags = allTags[name]
	_, inventory = allInv[name]
	return tags, inventory
}

// visibleRecords returns whether name shows in Tags and LoadInventory.
func visibleRecords(t *testing.T, st *HubState, name string) (tags, inventory bool) {
	t.Helper()
	allTags, err := st.Tags()
	if err != nil {
		t.Fatal(err)
	}
	allInv, err := st.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	_, tags = allTags[name]
	_, inventory = allInv[name]
	return tags, inventory
}

func giveRecords(t *testing.T, st *HubState, name string) {
	t.Helper()
	if err := st.SetTags(name, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveInventory(name, InventoryResult{Profiles: []InventoryProfile{{Name: "dev"}}}); err != nil {
		t.Fatal(err)
	}
}

// TestRevokeRemovesMachineRecords (D18): revoking a machine removes its tags
// and stored inventory from disk, other machines keep theirs, and a new
// machine enrolled under the name starts clean.
func TestRevokeRemovesMachineRecords(t *testing.T) {
	e := startHub(t, nil)
	joinChild(t, e.inviteCaps(t, "m1", RoleReadWrite, CapInventory), "")
	joinChild(t, e.inviteCaps(t, "m2", RoleReadWrite, CapInventory), "")
	giveRecords(t, e.st, "m1")
	giveRecords(t, e.st, "m2")

	if err := e.st.Revoke("m1"); err != nil {
		t.Fatal(err)
	}
	if tags, inv := storedRecords(t, e.st, "m1"); tags || inv {
		t.Fatalf("revoked machine kept records on disk: tags %v, inventory %v", tags, inv)
	}
	if tags, inv := visibleRecords(t, e.st, "m2"); !tags || !inv {
		t.Fatalf("other machine lost records: tags %v, inventory %v", tags, inv)
	}

	joinChild(t, e.inviteCaps(t, "m1", RoleReadWrite, CapInventory), "")
	if tags, inv := visibleRecords(t, e.st, "m1"); tags || inv {
		t.Fatalf("new machine inherited records: tags %v, inventory %v", tags, inv)
	}
}

// TestLeaveRemovesMachineRecords: a child leaving (its own revoke) removes its
// records too.
func TestLeaveRemovesMachineRecords(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "leaver", RoleReadWrite), "")
	giveRecords(t, e.st, "leaver")
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Leave(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Agent("leaver"); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("agent after leave: %v", err)
	}
	if tags, inv := storedRecords(t, e.st, "leaver"); tags || inv {
		t.Fatalf("left machine kept records: tags %v, inventory %v", tags, inv)
	}
}

// TestRevokeStandsWhenCleanupFails: a records file that cannot be rewritten
// never keeps a revoked credential working. Revoke reports the leftovers, the
// other file is still cleaned, and a child leaving gets its answer.
func TestRevokeStandsWhenCleanupFails(t *testing.T) {
	e := startHub(t, nil)
	joinChild(t, e.invite(t, "m1", RoleReadWrite), "")
	c2 := joinChild(t, e.invite(t, "m2", RoleReadWrite), "")
	if err := e.st.SaveInventory("m1", InventoryResult{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.st.Dir(), tagsFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := e.st.Revoke("m1")
	if !errors.Is(err, ErrCleanupIncomplete) {
		t.Fatalf("revoke with a broken tags file: %v", err)
	}
	if _, err := e.st.Agent("m1"); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("agent still enrolled: %v", err)
	}
	all, err := e.st.readInventory()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := all["m1"]; ok {
		t.Fatal("inventory kept because the tags file was broken")
	}

	a, err := NewAgent(c2.binding, c2.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Leave(context.Background()); err != nil {
		t.Fatalf("leave with a broken tags file: %v", err)
	}
	if _, err := e.st.Agent("m2"); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("agent still enrolled after leave: %v", err)
	}
}

// TestStaleRecordsNeverReachNewMachine: records an older envmgr left behind
// for a revoked name are hidden while the name is free, removed when a
// machine enrolls under it, and an enrollment that cannot remove them is
// refused without spending the invite.
func TestStaleRecordsNeverReachNewMachine(t *testing.T) {
	e := startHub(t, nil)
	dir := e.st.Dir()
	if err := writeJSONFile(filepath.Join(dir, tagsFile), map[string][]string{"ghost": {"work"}}); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(dir, inventoryFile), map[string]InventoryResult{"ghost": {}}); err != nil {
		t.Fatal(err)
	}
	if tags, inv := visibleRecords(t, e.st, "ghost"); tags || inv {
		t.Fatalf("records of a name nobody holds are visible: tags %v, inventory %v", tags, inv)
	}
	if err := e.st.SetTags("ghost", []string{"x"}); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("tags of an unknown machine: %v", err)
	}

	joinChild(t, e.invite(t, "ghost", RoleReadWrite), "")
	if tags, inv := storedRecords(t, e.st, "ghost"); tags || inv {
		t.Fatalf("enrollment kept stale records: tags %v, inventory %v", tags, inv)
	}

	// A broken tags file: the enrollment is refused and the invite stays.
	if err := e.st.Revoke("ghost"); err != nil {
		t.Fatal(err)
	}
	code := e.invite(t, "ghost", RoleReadWrite)
	if err := os.WriteFile(filepath.Join(dir, tagsFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, err := Join(context.Background(), filepath.Join(home, "agent"), code, "", false); err == nil {
		t.Fatal("enrolled although stale records could not be checked")
	}
	if err := os.Remove(filepath.Join(dir, tagsFile)); err != nil {
		t.Fatal(err)
	}
	joinChild(t, code, "")
}

// TestRemoveInventoryGrantDropsInventory: removing the inventory grant removes
// the stored inventory with it (tags stay), and an upload authenticated before
// the removal or sent after it stores nothing. Removing another grant leaves
// the inventory alone.
func TestRemoveInventoryGrantDropsInventory(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.inviteCaps(t, "m1", RoleReadWrite, CapInventory, CapHosts), "")
	giveRecords(t, e.st, "m1")
	if err := e.st.RemoveAgentCap("m1", CapHosts); err != nil {
		t.Fatal(err)
	}
	if tags, inv := storedRecords(t, e.st, "m1"); !tags || !inv {
		t.Fatalf("after removing the hosts grant: tags %v, inventory %v", tags, inv)
	}

	before, err := e.st.Agent("m1") // a request authenticated before the removal
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.RemoveAgentCap("m1", CapInventory); err != nil {
		t.Fatal(err)
	}
	if tags, inv := storedRecords(t, e.st, "m1"); !tags || inv {
		t.Fatalf("after removing the inventory grant: tags %v, inventory %v", tags, inv)
	}
	report := InventoryResult{Profiles: []InventoryProfile{{Name: "dev"}}}
	if _, err := e.st.saveUploadedInventory(before, report); !errors.Is(err, errInventoryNotGranted) {
		t.Fatalf("upload authenticated before the removal: %v", err)
	}
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/inventory", c.binding.Credential, report, nil)
	if StatusOf(err) != http.StatusForbidden {
		t.Fatalf("upload after the removal: %v", err)
	}
	if _, inv := storedRecords(t, e.st, "m1"); inv {
		t.Fatal("an inventory was stored without the grant")
	}
}

// TestEnrollNamesTheFileToRepair: an enrollment refused because the records
// of a revoked machine cannot be checked says which file is broken (the hub
// logs it), keeps the invite, and goes through once the file is repaired.
func TestEnrollNamesTheFileToRepair(t *testing.T) {
	st := NewHubState(t.TempDir())
	secret, _, err := st.CreateInvite("kid", RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{tagsFile, inventoryFile} {
		path := filepath.Join(st.Dir(), file)
		if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Enroll(secret, ""); err == nil || !strings.Contains(err.Error(), file) {
			t.Fatalf("enroll with a broken %s: %v", file, err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.Enroll(secret, ""); err != nil {
		t.Fatalf("enroll after the repair: %v", err)
	}
}

// TestRemoveGrantStandsWhenCleanupFails: removing the inventory grant when the
// stored inventory cannot be rewritten still removes the grant, and says so
// with ErrCleanupIncomplete, so a caller reports the removal as made (with a
// warning), not as a failure. A grant with nothing to clean up is unaffected.
func TestRemoveGrantStandsWhenCleanupFails(t *testing.T) {
	e := startHub(t, nil)
	joinChild(t, e.inviteCaps(t, "m1", RoleReadWrite, CapInventory, CapHosts), "")
	if err := os.WriteFile(filepath.Join(e.st.Dir(), inventoryFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.st.RemoveAgentCap("m1", CapHosts); err != nil {
		t.Fatalf("removing the hosts grant with a broken inventory file: %v", err)
	}
	err := e.st.RemoveAgentCap("m1", CapInventory)
	if !errors.Is(err, ErrCleanupIncomplete) {
		t.Fatalf("removing the inventory grant with a broken inventory file: %v", err)
	}
	a, err := e.st.Agent("m1")
	if err != nil {
		t.Fatal(err)
	}
	if HasCap(a.Caps, CapInventory) || HasCap(a.Caps, CapHosts) {
		t.Fatalf("grants after the removals: %v", a.Caps)
	}
	if err := e.st.RemoveAgentCap("m1", CapInventory); !errors.Is(err, ErrCapNotGranted) {
		t.Fatalf("removing it again: %v", err)
	}
}

// TestSetTagsUnknownMachine: tags of a machine that is not enrolled cannot be
// set, and a rewrite drops entries of revoked machines.
func TestSetTagsUnknownMachine(t *testing.T) {
	e := startHub(t, nil)
	if err := e.st.SetTags("nobody", []string{"work"}); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("SetTags of an unknown machine: %v", err)
	}
	joinChild(t, e.invite(t, "m1", RoleReadWrite), "")
	if err := writeJSONFile(filepath.Join(e.st.Dir(), tagsFile), map[string][]string{"old": {"x"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetTags("m1", []string{"work"}); err != nil {
		t.Fatal(err)
	}
	if tags, _ := storedRecords(t, e.st, "old"); tags {
		t.Fatal("rewrite kept the tags of a machine that is not enrolled")
	}
}
