package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostspec"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// writeHostsFile writes a hosts file into a temp directory whose managed
// block holds groups (written by the hosts package itself) and returns its
// path.
func writeHostsFile(t *testing.T, groups []hosts.Group) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hosts")
	renderHostsFile(t, path, groups)
	return path
}

// renderHostsFile (re)writes path as a hosts file whose managed block holds
// groups, rendered by the hosts package itself.
func renderHostsFile(t *testing.T, path string, groups []hosts.Group) {
	t.Helper()
	doc, err := hosts.Parse([]byte("127.0.0.1 localhost\n"))
	if err != nil {
		t.Fatal(err)
	}
	doc.Groups = groups
	if err := os.WriteFile(path, doc.Render(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sampleHostsGroups() []hosts.Group {
	return []hosts.Group{
		{Name: "default", Enabled: true, Entries: []hosts.Entry{
			{IP: "10.0.0.1", Hostnames: []string{"api.local", "www.api.local"}},
		}},
		{Name: "lab", Enabled: false, Entries: []hosts.Entry{
			{IP: "fd00::7", Hostnames: []string{"lab.local"}},
		}},
	}
}

// The entries of the managed block reach the inventory only with the hosts
// grant; without it the summary is the flag, the count and the applied
// profile, and no IP or hostname appears anywhere in the JSON.
func TestInventoryHostsEntriesOnlyWithHostsGrant(t *testing.T) {
	path := writeHostsFile(t, sampleHostsGroups())
	home := t.TempDir()
	store := &profile.Store{Dir: home}

	without, err := CollectInventoryFor(context.Background(), store, path, home, []string{CapInventory})
	if err != nil {
		t.Fatal(err)
	}
	if without.Hosts == nil || !without.Hosts.HasManagedBlock || without.Hosts.GroupCount != 2 {
		t.Fatalf("summary without the hosts grant: %+v", without.Hosts)
	}
	if without.Hosts.Groups != nil || without.Hosts.Truncated {
		t.Fatal("groups sent without the hosts grant")
	}
	b, _ := json.Marshal(without)
	for _, leak := range []string{"10.0.0.1", "api.local", "lab.local", "fd00::7", `"groups"`} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("an entry of the block reached an inventory without the hosts grant (%s)", leak)
		}
	}
	// The inventory operation follows the grant of the target too.
	res := executeInventory(context.Background(), Target{Store: store, Caps: []string{CapInventory}, HostsFile: path}, home)
	if !res.OK || res.Inventory.Hosts == nil || res.Inventory.Hosts.Groups != nil {
		t.Fatalf("inventory operation without the hosts grant: ok=%v", res.OK)
	}

	with, err := CollectInventoryFor(context.Background(), store, path, home, []string{CapInventory, CapHosts})
	if err != nil {
		t.Fatal(err)
	}
	want := []InventoryHostsGroup{
		{Name: "default", Enabled: true, Entries: []InventoryHostsEntry{{IP: "10.0.0.1", Hostnames: []string{"api.local", "www.api.local"}}}},
		{Name: "lab", Enabled: false, Entries: []InventoryHostsEntry{{IP: "fd00::7", Hostnames: []string{"lab.local"}}}},
	}
	if with.Hosts == nil || fmt.Sprint(with.Hosts.Groups) != fmt.Sprint(want) || with.Hosts.Truncated {
		t.Fatalf("groups with the hosts grant: %+v", with.Hosts)
	}
	res = executeInventory(context.Background(), Target{Store: store, Caps: []string{CapInventory, CapHosts}, HostsFile: path}, home)
	if !res.OK || res.Inventory.Hosts == nil || fmt.Sprint(res.Inventory.Hosts.Groups) != fmt.Sprint(want) {
		t.Fatalf("inventory operation with the hosts grant: ok=%v", res.OK)
	}
	// The plain collector (no grants) never includes them.
	plain, err := CollectInventory(context.Background(), store, path, home)
	if err != nil || plain.Hosts == nil || plain.Hosts.Groups != nil {
		t.Fatalf("CollectInventory sent groups: err=%v", err)
	}
}

// The bounds: 64 groups, 256 entries per group, 1024 entries in total and 16
// hostnames per entry. A cut keeps the first ones in file order and sets
// Truncated; nothing within the bounds sets it.
func TestInventoryHostsBounds(t *testing.T) {
	entry := func(i int) hosts.Entry {
		return hosts.Entry{IP: fmt.Sprintf("10.%d.%d.%d", i/65536%256, i/256%256, i%256), Hostnames: []string{fmt.Sprintf("h%d.local", i)}}
	}
	group := func(name string, from, n int) hosts.Group {
		g := hosts.Group{Name: name, Enabled: true}
		for i := range n {
			g.Entries = append(g.Entries, entry(from+i))
		}
		return g
	}

	t.Run("within the bounds", func(t *testing.T) {
		var gs []hosts.Group
		for i := range maxInventoryHostsGroups {
			gs = append(gs, group(fmt.Sprintf("g%d", i), i*16, 16)) // 1024 entries in all
		}
		gs[0].Entries[0].Hostnames = nil
		for i := range maxInventoryHostsNames {
			gs[0].Entries[0].Hostnames = append(gs[0].Entries[0].Hostnames, fmt.Sprintf("n%d.local", i))
		}
		out, cut := inventoryHostsGroups(gs)
		if cut || len(out) != maxInventoryHostsGroups || len(out[0].Entries[0].Hostnames) != maxInventoryHostsNames {
			t.Fatalf("cut=%v groups=%d", cut, len(out))
		}
	})
	t.Run("too many groups", func(t *testing.T) {
		var gs []hosts.Group
		for i := range maxInventoryHostsGroups + 3 {
			gs = append(gs, group(fmt.Sprintf("g%d", i), i, 1))
		}
		out, cut := inventoryHostsGroups(gs)
		if !cut || len(out) != maxInventoryHostsGroups || out[0].Name != "g0" || out[len(out)-1].Name != fmt.Sprintf("g%d", maxInventoryHostsGroups-1) {
			t.Fatalf("cut=%v groups=%d", cut, len(out))
		}
	})
	t.Run("too many entries in a group", func(t *testing.T) {
		out, cut := inventoryHostsGroups([]hosts.Group{group("big", 0, maxInventoryHostsGroupEntries+5), group("next", 1000, 2)})
		if !cut || len(out) != 2 || len(out[0].Entries) != maxInventoryHostsGroupEntries || len(out[1].Entries) != 2 {
			t.Fatalf("cut=%v", cut)
		}
		if out[0].Entries[0].IP != "10.0.0.0" || out[0].Entries[maxInventoryHostsGroupEntries-1].IP != "10.0.0.255" {
			t.Fatal("the first entries in file order were not kept")
		}
	})
	t.Run("too many entries in all", func(t *testing.T) {
		// The fifth group is cut by the total bound; the sixth is left out
		// rather than shown empty although it has entries.
		var gs []hosts.Group
		for i := range 6 {
			gs = append(gs, group(fmt.Sprintf("g%d", i), i*256, 250))
		}
		out, cut := inventoryHostsGroups(gs)
		total := 0
		for _, g := range out {
			total += len(g.Entries)
		}
		if !cut || total != maxInventoryHostsEntries || len(out) != 5 || len(out[4].Entries) != maxInventoryHostsEntries-4*250 {
			t.Fatalf("cut=%v total=%d groups=%d", cut, total, len(out))
		}
	})
	t.Run("total bound reached at a group's end", func(t *testing.T) {
		// 1024 entries fill four groups exactly; a fifth group with entries
		// is left out (and the report says it was cut), an empty one is not
		// a cut.
		var gs []hosts.Group
		for i := range 4 {
			gs = append(gs, group(fmt.Sprintf("g%d", i), i*256, 256))
		}
		if out, cut := inventoryHostsGroups(append(gs, hosts.Group{Name: "empty", Enabled: true})); cut || len(out) != 5 || len(out[4].Entries) != 0 {
			t.Fatalf("an empty group after the bound: cut=%v groups=%d", cut, len(out))
		}
		out, cut := inventoryHostsGroups(append(gs, group("more", 5000, 1)))
		if !cut || len(out) != 4 {
			t.Fatalf("a group with entries after the bound: cut=%v groups=%d", cut, len(out))
		}
	})
	t.Run("too many bytes", func(t *testing.T) {
		// At the count bounds, long hostnames would make an inventory of
		// about 4 MiB, which the hub refuses (MaxBodyBytes): the byte budget
		// cuts it well below that, keeping the first entries in file order.
		long := func(i, j int) string {
			label := strings.Repeat("a", 63)
			return fmt.Sprintf("%s.%s.%s.e%dn%d%s.local", label, label, label, i, j, strings.Repeat("b", 40))
		}
		var gs []hosts.Group
		for gi := range 4 {
			g := group(fmt.Sprintf("g%d", gi), gi*256, 256)
			for ei := range g.Entries {
				g.Entries[ei].Hostnames = nil
				for j := range maxInventoryHostsNames {
					g.Entries[ei].Hostnames = append(g.Entries[ei].Hostnames, long(gi*256+ei, j))
				}
			}
			gs = append(gs, g)
		}
		if _, err := hostspec.ValidHostname(gs[0].Entries[0].Hostnames[0]); err != nil {
			t.Fatalf("test hostname is not valid: %v", err)
		}
		out, cut := inventoryHostsGroups(gs)
		if !cut || len(out) == 0 || len(out[0].Entries) == 0 || out[0].Entries[0].IP != "10.0.0.0" {
			t.Fatalf("cut=%v groups=%d", cut, len(out))
		}
		inv := InventoryResult{Hosts: &InventoryHosts{HasManagedBlock: true, GroupCount: len(gs), Groups: out, Truncated: cut}}
		b, err := json.Marshal(inv)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > maxInventoryHostsBytes+4096 || len(b) >= MaxBodyBytes {
			t.Fatalf("inventory of %d bytes over the budget", len(b))
		}
		last := out[len(out)-1]
		if len(last.Entries) == 0 {
			t.Fatal("a group cut by the byte budget is shown empty")
		}
	})
	t.Run("too many hostnames", func(t *testing.T) {
		g := group("names", 0, 1)
		g.Entries[0].Hostnames = nil
		for i := range maxInventoryHostsNames + 4 {
			g.Entries[0].Hostnames = append(g.Entries[0].Hostnames, fmt.Sprintf("n%d.local", i))
		}
		out, cut := inventoryHostsGroups([]hosts.Group{g})
		names := out[0].Entries[0].Hostnames
		if !cut || len(names) != maxInventoryHostsNames || names[0] != "n0.local" || names[len(names)-1] != fmt.Sprintf("n%d.local", maxInventoryHostsNames-1) {
			t.Fatalf("cut=%v names=%d", cut, len(names))
		}
	})
	t.Run("through the collector", func(t *testing.T) {
		var gs []hosts.Group
		for i := range maxInventoryHostsGroups + 1 {
			gs = append(gs, group(fmt.Sprintf("g%d", i), i, 1))
		}
		path := writeHostsFile(t, gs)
		inv, err := CollectInventoryFor(context.Background(), nil, path, "", []string{CapHosts})
		if err != nil || inv.Hosts == nil || !inv.Hosts.Truncated || len(inv.Hosts.Groups) != maxInventoryHostsGroups || inv.Hosts.GroupCount != maxInventoryHostsGroups+1 {
			t.Fatalf("collector over the group bound: err=%v", err)
		}
	})
}

// A group name, IP or hostname that fails the hosts rules is left out (the
// whole entry, or the whole group for a bad name), never sent raw; the
// valid lines around it are kept, in canonical form.
func TestInventoryHostsInvalidLinesLeftOut(t *testing.T) {
	gs := []hosts.Group{
		{Name: "ok", Enabled: true, Entries: []hosts.Entry{
			{IP: "10.0.0.1", Hostnames: []string{"good.local"}},
			{IP: "10.0.0.300", Hostnames: []string{"badip.local"}},
			{IP: "10.0.0.2", Hostnames: []string{"fine.local", "bad name"}},
			{IP: "10.0.0.3", Hostnames: []string{"ctl\x01.local"}},
			{IP: "fe80::1%eth0", Hostnames: []string{"zone.local"}},
			{IP: "10.0.0.4", Hostnames: nil},
			{IP: "10.0.0.5", Hostnames: []string{"evil.local\n10.6.6.6 injected.local"}},
			{IP: "2001:DB8::1", Hostnames: []string{"UPPER.Local"}},
		}},
		{Name: "bad group\n# group: x", Enabled: true, Entries: []hosts.Entry{
			{IP: "10.9.9.9", Hostnames: []string{"hidden.local"}},
		}},
	}
	out, cut := inventoryHostsGroups(gs)
	if cut {
		t.Fatal("left-out lines are not a cut")
	}
	want := []InventoryHostsGroup{{Name: "ok", Enabled: true, Entries: []InventoryHostsEntry{
		{IP: "10.0.0.1", Hostnames: []string{"good.local"}},
		{IP: "2001:db8::1", Hostnames: []string{"upper.local"}},
	}}}
	if fmt.Sprint(out) != fmt.Sprint(want) {
		t.Fatalf("got %d groups, want only the valid lines", len(out))
	}
	b, _ := json.Marshal(out)
	for _, raw := range []string{"badip", "bad name", "ctl", "zone", "10.0.0.4", "injected", "hidden", "bad group"} {
		if strings.Contains(string(b), raw) {
			t.Fatalf("an invalid line was sent raw (%q)", raw)
		}
	}
}

// The inventory hash covers the groups: a change in the block (an entry, a
// group switched off) changes it, so the child's periodic upload, which
// skips an unchanged hash, sends the new block.
func TestInventoryHostsHashFollowsBlock(t *testing.T) {
	gs := sampleHostsGroups()
	path := writeHostsFile(t, gs)
	caps := []string{CapInventory, CapHosts}
	collect := func() string {
		t.Helper()
		inv, err := CollectInventoryFor(context.Background(), nil, path, "", caps)
		if err != nil {
			t.Fatal(err)
		}
		return inv.Hash
	}
	h1 := collect()
	if h1 != collect() {
		t.Fatal("hash changed with no change in the block")
	}
	write := func(gs []hosts.Group) { renderHostsFile(t, path, gs) }
	gs[0].Entries[0].IP = "10.0.0.9" // same group count, another entry
	write(gs)
	h2 := collect()
	if h2 == h1 {
		t.Fatal("hash unchanged after an entry changed")
	}
	gs[1].Enabled = true
	write(gs)
	if h3 := collect(); h3 == h2 {
		t.Fatal("hash unchanged after a group was switched on")
	}
}
