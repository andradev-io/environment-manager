package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

func webHostsInventory() remote.InventoryResult {
	return remote.InventoryResult{
		System: remote.InventorySystem{OS: "linux", Hostname: "kid-host"},
		Hosts: &remote.InventoryHosts{HasManagedBlock: true, GroupCount: 2, AppliedProfile: "dev", Truncated: true, Groups: []remote.InventoryHostsGroup{
			{Name: "default", Enabled: true, Entries: []remote.InventoryHostsEntry{{IP: "10.0.0.1", Hostnames: []string{"api.local", "www.api.local"}}}},
			{Name: "lab", Enabled: false, Entries: []remote.InventoryHostsEntry{}},
		}},
	}
}

// The panel's reads return the hosts groups of the stored inventory
// unchanged (the inventory and the machine detail), and reading them audits
// nothing. Without the hosts grant the same stored copy shows no groups, and
// removing the grant through the panel strips them.
func TestInventoryHostsWebPassesGroups(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts, remote.CapInventory)
	parent := e.state.Dir()
	if err := e.state.SaveInventory("kid", webHostsInventory()); err != nil {
		t.Fatal(err)
	}
	want := webHostsInventory().Hosts

	rec := hdlDo(t, e.handler, http.MethodGet, "/api/v1/machines/kid/inventory", e.sess, "", nil)
	hdlWant(t, "inventory", rec, http.StatusOK)
	var inv remote.InventoryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &inv); err != nil {
		t.Fatal(err)
	}
	if inv.Hosts == nil || fmt.Sprintf("%+v", *inv.Hosts) != fmt.Sprintf("%+v", *want) {
		t.Fatalf("inventory hosts %+v, want %+v", inv.Hosts, want)
	}
	// The raw JSON carries the field names the panel reads.
	for _, k := range []string{`"groups":[`, `"enabled":false`, `"entries":[]`, `"hostnames":["api.local","www.api.local"]`, `"truncated":true`} {
		if !strings.Contains(rec.Body.String(), k) {
			t.Fatalf("inventory JSON lacks %s", k)
		}
	}

	rec = hdlDo(t, e.handler, http.MethodGet, "/api/v1/machines/kid", e.sess, "", nil)
	hdlWant(t, "machine detail", rec, http.StatusOK)
	var detail struct {
		Inventory *remote.InventoryResult `json:"inventory"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Inventory == nil || detail.Inventory.Hosts == nil || fmt.Sprintf("%+v", *detail.Inventory.Hosts) != fmt.Sprintf("%+v", *want) {
		t.Fatal("machine detail does not pass the hosts groups through")
	}
	if raw := hdlAuditRaw(t, parent); raw != "" {
		t.Fatalf("reading the inventory was audited: %s", raw)
	}

	// Removing the hosts grant removes the groups from what the panel reads.
	hdlWant(t, "remove the hosts grant", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/kid/grants/hosts", e.sess, "",
		map[string]string{"totpCode": e.code(t)}), http.StatusOK)
	rec = hdlDo(t, e.handler, http.MethodGet, "/api/v1/machines/kid/inventory", e.sess, "", nil)
	hdlWant(t, "inventory after the grant removal", rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "api.local") || strings.Contains(rec.Body.String(), `"groups"`) {
		t.Fatal("groups shown after the hosts grant was removed")
	}
}

// A machine without the hosts grant never shows groups, even when a stored
// copy holds some.
func TestInventoryHostsWebHidesGroupsWithoutGrant(t *testing.T) {
	e := newHostsEnv(t, remote.CapInventory)
	if err := e.state.SaveInventory("kid", webHostsInventory()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/machines/kid/inventory", "/api/v1/machines/kid"} {
		rec := hdlDo(t, e.handler, http.MethodGet, path, e.sess, "", nil)
		hdlWant(t, path, rec, http.StatusOK)
		body := rec.Body.String()
		if strings.Contains(body, "api.local") || strings.Contains(body, `"groups"`) || strings.Contains(body, `"truncated"`) {
			t.Fatalf("%s shows groups without the hosts grant", path)
		}
		if !strings.Contains(body, `"groupCount":2`) {
			t.Fatalf("%s lost the hosts summary", path)
		}
	}
}
