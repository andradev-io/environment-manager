package remote

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// validHostsInventory is an upload whose hosts groups pass every rule.
func validHostsInventory() InventoryResult {
	return InventoryResult{
		System: InventorySystem{OS: "linux", Hostname: "kid-host"},
		Hosts: &InventoryHosts{HasManagedBlock: true, GroupCount: 2, Groups: []InventoryHostsGroup{
			{Name: "default", Enabled: true, Entries: []InventoryHostsEntry{{IP: "10.0.0.1", Hostnames: []string{"api.local"}}}},
			{Name: "lab", Enabled: false, Entries: []InventoryHostsEntry{{IP: "fd00::7", Hostnames: []string{"lab.local", "db.lab.local"}}}},
		}},
	}
}

// storedInventoryFile returns the raw inventory.json of the hub state st.
func storedInventoryFile(t *testing.T, st *HubState) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(st.Dir(), inventoryFile))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// The uploaded inventory is untrusted: hosts groups over a bound or with a
// group name, IP or hostname that fails the hosts rules (control characters
// included) refuse the whole upload with 400, like a body that does not
// decode; the stored inventory stays as it was and the answer names no
// value. A valid upload is stored, in canonical form, with a hash that
// covers the groups.
func TestInventoryHostsHubRefusesHostileUpload(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, &captureNotifier{}, &fakeTimers{}, clock)
	_, cred := enrollAgent(t, h.state, "kid", RoleReadWrite, CapInventory, CapHosts)
	upload := func(inv InventoryResult) (int, string) {
		t.Helper()
		clock.add(time.Hour) // a fresh upload budget for every case
		w := agentRequest(t, h, http.MethodPost, "/v1/agent/inventory", cred, inv)
		return w.Code, w.Body.String()
	}

	valid := validHostsInventory()
	valid.Hosts.Groups[0].Entries[0].Hostnames = []string{"API.Local"}
	valid.Hosts.Groups[1].Entries[0].IP = "FD00:0:0::7"
	if code, body := upload(valid); code != http.StatusNoContent {
		t.Fatalf("valid upload: %d %s", code, body)
	}
	all, err := h.state.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	stored := all["kid"]
	want := validHostsInventory().Hosts.Groups
	if stored.Hosts == nil || fmt.Sprint(stored.Hosts.Groups) != fmt.Sprint(want) {
		t.Fatalf("stored groups %+v, want the canonical %+v", stored.Hosts, want)
	}
	if stored.Hash != computeInventoryHash(stored) {
		t.Fatal("stored hash is not the hub's")
	}
	noGroups := stored
	noGroups.Hosts = &InventoryHosts{HasManagedBlock: true, GroupCount: 2}
	if computeInventoryHash(noGroups) == stored.Hash {
		t.Fatal("the inventory hash does not cover the hosts groups")
	}
	before := storedInventoryFile(t, h.state)

	entries := func(n int) []InventoryHostsEntry {
		out := make([]InventoryHostsEntry, n)
		for i := range out {
			out[i] = InventoryHostsEntry{IP: fmt.Sprintf("10.1.%d.%d", i/256, i%256), Hostnames: []string{fmt.Sprintf("h%d.local", i)}}
		}
		return out
	}
	names := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("n%d.local", i)
		}
		return out
	}
	manyGroups := func(n, each int) []InventoryHostsGroup {
		out := make([]InventoryHostsGroup, n)
		for i := range out {
			out[i] = InventoryHostsGroup{Name: fmt.Sprintf("g%d", i), Enabled: true, Entries: entries(each)}
		}
		return out
	}
	one := func(name, ip string, hostnames ...string) []InventoryHostsGroup {
		return []InventoryHostsGroup{{Name: name, Enabled: true, Entries: []InventoryHostsEntry{{IP: ip, Hostnames: hostnames}}}}
	}
	cases := []struct {
		what   string
		groups []InventoryHostsGroup
		marker string // a value that must not come back in the answer
	}{
		{"too many groups", manyGroups(maxInventoryHostsGroups+1, 0), ""},
		{"too many entries in a group", []InventoryHostsGroup{{Name: "big", Enabled: true, Entries: entries(maxInventoryHostsGroupEntries + 1)}}, ""},
		{"too many entries in all", manyGroups(5, 205), ""},
		{"too many hostnames", one("ok", "10.0.0.1", names(maxInventoryHostsNames+1)...), ""},
		{"invalid IP", one("ok", "10.0.0.300", "a.local"), "10.0.0.300"},
		{"IP with a zone", one("ok", "fe80::1%eth0", "a.local"), "eth0"},
		{"invalid hostname", one("ok", "10.0.0.1", "bad_name!.local"), "bad_name"},
		{"control character in a hostname", one("ok", "10.0.0.1", "ctl\x01x.local"), "ctl"},
		{"newline in a hostname", one("ok", "10.0.0.1", "a.local\n10.6.6.6 evil.local"), "evil.local"},
		{"no hostname", one("ok", "10.0.0.1"), ""},
		{"invalid group name", one("bad group", "10.0.0.1", "a.local"), "bad group"},
		{"control character in a group name", one("g\x1b[31m", "10.0.0.1", "a.local"), "[31m"},
		{"empty group name", one("", "10.0.0.1", "a.local"), ""},
		{"a group name twice", append(one("dup", "10.0.0.1", "a.local"), one("dup", "10.0.0.2", "b.local")...), ""},
	}
	for _, c := range cases {
		inv := validHostsInventory()
		inv.Hosts.Groups = c.groups
		code, body := upload(inv)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: got %d, want 400", c.what, code)
		}
		if c.marker != "" && strings.Contains(body, c.marker) {
			t.Fatalf("%s: the answer repeats the value", c.what)
		}
		if got := storedInventoryFile(t, h.state); got != before {
			t.Fatalf("%s: the refused upload changed the stored inventory", c.what)
		}
	}

	// Exactly at the bounds is accepted.
	inv := validHostsInventory()
	inv.Hosts.Groups = manyGroups(maxInventoryHostsGroups, maxInventoryHostsEntries/maxInventoryHostsGroups)
	inv.Hosts.Groups[0].Entries[0].Hostnames = names(maxInventoryHostsNames)
	inv.Hosts.Truncated = true
	if code, body := upload(inv); code != http.StatusNoContent {
		t.Fatalf("upload at the bounds: %d %s", code, body)
	}
	if all, _ := h.state.LoadInventory(); all["kid"].Hosts == nil || !all["kid"].Hosts.Truncated || len(all["kid"].Hosts.Groups) != maxInventoryHostsGroups {
		t.Fatal("upload at the bounds not stored as sent")
	}

	// An older child sends no groups (or no hosts at all): still accepted.
	old := validHostsInventory()
	old.Hosts.Groups = nil
	if code, body := upload(old); code != http.StatusNoContent {
		t.Fatalf("older child: %d %s", code, body)
	}
	old.Hosts = nil
	if code, body := upload(old); code != http.StatusNoContent {
		t.Fatalf("older child without hosts: %d %s", code, body)
	}
}

// The hub never stores or shows groups for a machine whose record lacks the
// hosts grant: an upload carrying them is accepted with the groups dropped
// (the rest of the inventory is good), a grant removed after the request was
// authenticated drops them under the lock, removing the grant strips the
// stored ones, and a stored copy that still holds some is never shown.
func TestInventoryHostsHubDropsGroupsWithoutHostsGrant(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, &captureNotifier{}, &fakeTimers{}, clock)
	_, cred := enrollAgent(t, h.state, "nohosts", RoleReadWrite, CapInventory)

	w := agentRequest(t, h, http.MethodPost, "/v1/agent/inventory", cred, validHostsInventory())
	if w.Code != http.StatusNoContent {
		t.Fatalf("upload without the hosts grant: %d %s", w.Code, w.Body)
	}
	all, err := h.state.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	got := all["nohosts"]
	if got.Hosts == nil || got.Hosts.Groups != nil || got.Hosts.Truncated || !got.Hosts.HasManagedBlock || got.Hosts.GroupCount != 2 {
		t.Fatalf("stored hosts summary %+v", got.Hosts)
	}
	if got.Hash != computeInventoryHash(got) {
		t.Fatal("hash not computed over what was stored")
	}
	if raw := storedInventoryFile(t, h.state); strings.Contains(raw, "api.local") || strings.Contains(raw, "10.0.0.1") {
		t.Fatal("groups of a machine without the hosts grant were stored")
	}

	// A grant removed between authentication and storage: dropped under the lock.
	rec, _ := enrollAgent(t, h.state, "racer", RoleReadWrite, CapInventory, CapHosts)
	if err := h.state.RemoveAgentCap("racer", CapHosts); err != nil {
		t.Fatal(err)
	}
	if _, err := h.state.saveUploadedInventory(rec, validHostsInventory()); err != nil {
		t.Fatal(err)
	}
	if raw := storedInventoryFile(t, h.state); strings.Contains(raw, "api.local") {
		t.Fatal("groups stored after the hosts grant was removed")
	}

	// Removing the hosts grant strips the stored groups.
	_, kidCred := enrollAgent(t, h.state, "kid", RoleReadWrite, CapInventory, CapHosts)
	if w := agentRequest(t, h, http.MethodPost, "/v1/agent/inventory", kidCred, validHostsInventory()); w.Code != http.StatusNoContent {
		t.Fatalf("upload with the hosts grant: %d %s", w.Code, w.Body)
	}
	if all, _ := h.state.LoadInventory(); all["kid"].Hosts == nil || len(all["kid"].Hosts.Groups) != 2 {
		t.Fatal("groups of a machine with the hosts grant not stored")
	}
	if err := h.state.RemoveAgentCap("kid", CapHosts); err != nil {
		t.Fatal(err)
	}
	if raw := storedInventoryFile(t, h.state); strings.Contains(raw, "api.local") {
		t.Fatal("stored groups kept after the hosts grant was removed")
	}
	all, err = h.state.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	if kid := all["kid"]; kid.Hosts == nil || kid.Hosts.Groups != nil || kid.Hash != computeInventoryHash(kid) {
		t.Fatalf("kid after the grant removal: %+v", kid.Hosts)
	}

	// A stored copy that still holds groups (an older hub wrote it) is never
	// shown for a machine without the grant.
	if err := h.state.SaveInventory("nohosts", validHostsInventory()); err != nil {
		t.Fatal(err)
	}
	all, err = h.state.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	if nh := all["nohosts"]; nh.Hosts == nil || nh.Hosts.Groups != nil {
		t.Fatal("groups shown for a machine without the hosts grant")
	}
}

// End to end: a child granted hosts and inventory uploads its block's
// entries on connect and the hub stores them; a child with the inventory
// grant only uploads the summary.
func TestInventoryHostsAgentUpload(t *testing.T) {
	e := startHub(t, nil)
	path := writeHostsFile(t, sampleHostsGroups())
	t.Setenv("ENVMGR_HOSTS_FILE", path)
	for _, c := range []struct {
		name       string
		caps       []string
		wantGroups int
	}{
		{"with-hosts", []string{CapInventory, CapHosts}, 2},
		{"inventory-only", []string{CapInventory}, 0},
	} {
		ch := joinChild(t, e.inviteCaps(t, c.name, RoleReadWrite, c.caps...), "")
		a, err := NewAgent(ch.binding, ch.store, nil)
		if err != nil {
			t.Fatal(err)
		}
		a.HostsFile = path
		a.MaxBackoff = 200 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() { _ = a.Run(ctx) }()
		var got InventoryResult
		waitFor(t, func() bool {
			all, err := e.st.LoadInventory()
			if err != nil {
				return false
			}
			var ok bool
			got, ok = all[c.name]
			return ok
		})
		if got.Hosts == nil || got.Hosts.GroupCount != 2 || len(got.Hosts.Groups) != c.wantGroups {
			t.Fatalf("%s: stored hosts %+v", c.name, got.Hosts)
		}
		if c.wantGroups > 0 && (got.Hosts.Groups[1].Name != "lab" || got.Hosts.Groups[1].Enabled || got.Hosts.Groups[1].Entries[0].IP != "fd00::7") {
			t.Fatalf("%s: stored groups %+v", c.name, got.Hosts.Groups)
		}
	}
}

// The live inventory operation relayed through the hub (what `envmgr parent
// inventory` shows) follows the same rules as an upload: the child's answer
// is untrusted, so groups that break the hosts rules or the bounds are
// dropped (the rest of the answer is kept; refusing it would leave the relay
// waiting), and the groups are shown only while the hub's record holds the
// hosts grant. A grant removal changes only the hub's record: the child may
// still send the groups, and the relay must drop them.
func TestInventoryHostsRelayKeepsToHostsGrant(t *testing.T) {
	h := newTestHub(t, &captureNotifier{}, &fakeTimers{}, nil)
	logs := &syncBuf{}
	h.log = log.New(logs, "", 0)
	_, cred := enrollAgent(t, h.state, "kid", RoleReadWrite, CapInventory, CapHosts)
	c := h.pollBegins("kid")
	h.pollEnds("kid", c)

	// relay runs the inventory operation; the fake child takes the job off
	// its queue, calls between (if any) and posts answer as the job's result.
	relay := func(answer InventoryResult, between func()) Result {
		t.Helper()
		type outcome struct {
			res Result
			err error
		}
		out := make(chan outcome, 1)
		go func() {
			res, err := h.Relay(context.Background(), "kid", Job{Op: OpInventory})
			out <- outcome{res, err}
		}()
		var pj *pendingJob
		select {
		case pj = <-c.queue:
		case <-time.After(5 * time.Second):
			t.Fatal("the job never reached the queue")
		}
		if between != nil {
			between()
		}
		w := agentRequest(t, h, http.MethodPost, "/v1/agent/result/"+pj.job.ID, cred, Result{OK: true, Inventory: &answer})
		if w.Code != http.StatusNoContent {
			t.Fatalf("posting the answer: %d %s", w.Code, w.Body)
		}
		select {
		case o := <-out:
			if o.err != nil || !o.res.OK || o.res.Inventory == nil || o.res.Inventory.Hosts == nil {
				t.Fatalf("relay: %+v %v", o.res, o.err)
			}
			if o.res.Inventory.System.Hostname != "kid-host" || o.res.Inventory.Hosts.GroupCount != 2 {
				t.Fatalf("the rest of the answer was not kept: %+v", o.res.Inventory)
			}
			return o.res
		case <-time.After(5 * time.Second):
			t.Fatal("the relay never ended")
		}
		return Result{}
	}

	// With the grant, valid groups come back, in canonical form.
	valid := validHostsInventory()
	valid.Hosts.Groups[0].Entries[0].Hostnames = []string{"API.Local"}
	valid.Hosts.Truncated = true
	res := relay(valid, nil)
	if want := validHostsInventory().Hosts.Groups; fmt.Sprint(res.Inventory.Hosts.Groups) != fmt.Sprint(want) || !res.Inventory.Hosts.Truncated {
		t.Fatalf("relayed groups %+v, want the canonical %+v", res.Inventory.Hosts, want)
	}

	// Hostile groups are dropped, never shown or logged.
	hostile := []struct {
		what   string
		groups []InventoryHostsGroup
		marker string
	}{
		{"invalid IP", []InventoryHostsGroup{{Name: "ok", Enabled: true, Entries: []InventoryHostsEntry{{IP: "10.0.0.300", Hostnames: []string{"marker-ip.local"}}}}}, "marker-ip"},
		{"control character", []InventoryHostsGroup{{Name: "ok", Enabled: true, Entries: []InventoryHostsEntry{{IP: "10.0.0.1", Hostnames: []string{"marker\x1b[31m.local"}}}}}, "marker"},
		{"bad group name", []InventoryHostsGroup{{Name: "marker group\n", Enabled: true}}, "marker group"},
		{"too many groups", func() []InventoryHostsGroup {
			out := make([]InventoryHostsGroup, maxInventoryHostsGroups+1)
			for i := range out {
				out[i] = InventoryHostsGroup{Name: fmt.Sprintf("marker%d", i), Enabled: true}
			}
			return out
		}(), "marker0"},
	}
	for _, tc := range hostile {
		inv := validHostsInventory()
		inv.Hosts.Groups = tc.groups
		inv.Hosts.Truncated = true
		res := relay(inv, nil)
		if res.Inventory.Hosts.Groups != nil || res.Inventory.Hosts.Truncated {
			t.Fatalf("%s: hostile groups relayed: %+v", tc.what, res.Inventory.Hosts)
		}
		if strings.Contains(logs.String(), tc.marker) {
			t.Fatalf("%s: the log repeats the value", tc.what)
		}
	}
	if !strings.Contains(logs.String(), "invalid hosts groups") {
		t.Fatal("the dropped groups were not logged")
	}

	// The grant removed while the child runs the job: dropped.
	res = relay(validHostsInventory(), func() {
		if err := h.state.RemoveAgentCap("kid", CapHosts); err != nil {
			t.Fatal(err)
		}
	})
	if res.Inventory.Hosts.Groups != nil {
		t.Fatalf("groups relayed after the hosts grant was removed: %+v", res.Inventory.Hosts.Groups)
	}
	// And any later relay while the record lacks the grant.
	if res := relay(validHostsInventory(), nil); res.Inventory.Hosts.Groups != nil {
		t.Fatal("groups relayed for a machine without the hosts grant")
	}
}
