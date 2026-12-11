package remote

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// TestPutKeepsHostsAndSource (D21): a put without hosts entries (the panel's
// edit, a template push) replaces the variables and keeps the profile's hosts
// entries and config-server source; a put with entries replaces them and
// still keeps the source; a put of a new profile is built from the job alone.
// Every put marks the profile RemoteWritten, as before.
func TestPutKeepsHostsAndSource(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	src := &profile.Source{Type: profile.SourceConfigServer, Server: "https://config.invalid", App: "api", Env: "dev"}
	before := []profile.HostEntry{{IP: "10.0.0.5", Names: []string{"api.dev.local"}}}
	if err := st.Save(profile.Profile{Name: "dev", Vars: map[string]string{"OLD": "1"}, Hosts: before, Source: src}); err != nil {
		t.Fatal(err)
	}
	target := Target{Store: st, Role: RoleReadWrite, HostsFile: tempHosts(t)}
	put := func(args JobArgs) profile.Profile {
		t.Helper()
		if res := ExecuteJob(target, Job{Op: OpPut, Args: args}); !res.OK {
			t.Fatalf("put %+v: %+v", args, res)
		}
		p, err := st.Get(args.Profile)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	p := put(JobArgs{Profile: "dev", Vars: map[string]string{"NEW": "2"}})
	if !reflect.DeepEqual(p.Vars, map[string]string{"NEW": "2"}) {
		t.Fatalf("vars not replaced: %v", p.Vars)
	}
	if !reflect.DeepEqual(p.Hosts, before) {
		t.Fatalf("hosts entries lost: %+v", p.Hosts)
	}
	if p.Source == nil || *p.Source != *src {
		t.Fatalf("config-server source lost: %+v", p.Source)
	}
	if !p.RemoteWritten {
		t.Fatal("put did not mark the profile RemoteWritten")
	}

	after := []profile.HostEntry{{IP: "10.0.0.6", Names: []string{"web.dev.local"}}}
	p = put(JobArgs{Profile: "dev", Vars: map[string]string{"NEW": "3"}, Hosts: after})
	if !reflect.DeepEqual(p.Hosts, after) {
		t.Fatalf("hosts entries not replaced: %+v", p.Hosts)
	}
	if p.Source == nil || *p.Source != *src {
		t.Fatalf("config-server source lost on a put with hosts: %+v", p.Source)
	}

	p = put(JobArgs{Profile: "fresh", Vars: map[string]string{"A": "1"}})
	if !reflect.DeepEqual(p.Vars, map[string]string{"A": "1"}) || len(p.Hosts) != 0 || p.Source != nil || !p.RemoteWritten {
		t.Fatalf("new profile: %+v", p)
	}
}

// TestAgentMarksInventoryDirtyAfterChange: the child marks its inventory dirty
// after every successful job that changed it (put, set, unset, delete, hosts
// edits), and only then: not after a read, a failure, a dry run, or without
// the inventory grant.
func TestAgentMarksInventoryDirtyAfterChange(t *testing.T) {
	withInv := []string{CapInventory, CapHosts}
	cases := []struct {
		name string
		job  string
		caps []string
		ok   bool
		want bool
	}{
		{"put", `{"id":"%ID%","op":"put","args":{"profile":"dev","vars":{"A":"1"}}}`, withInv, true, true},
		{"set", `{"id":"%ID%","op":"set","args":{"profile":"dev","var":"K","value":"v"}}`, withInv, true, true},
		{"unset", `{"id":"%ID%","op":"unset","args":{"profile":"dev","var":"OLD"}}`, withInv, true, true},
		{"delete", `{"id":"%ID%","op":"delete","args":{"profile":"dev"}}`, withInv, true, true},
		{"hosts add", `{"id":"%ID%","op":"hosts.add","args":{"ip":"10.0.0.5","hostnames":["api.dev.local"],"group":"dev"}}`, withInv, true, true},
		{"hosts dry run", `{"id":"%ID%","op":"hosts.add","args":{"ip":"10.0.0.5","hostnames":["api.dev.local"],"group":"dev","dryRun":true}}`, withInv, true, false},
		{"get", `{"id":"%ID%","op":"get","args":{"profile":"dev"}}`, withInv, true, false},
		{"list", `{"id":"%ID%","op":"list"}`, withInv, true, false},
		{"failed", `{"id":"%ID%","op":"unset","args":{"profile":"nope","var":"K"}}`, withInv, false, false},
		{"no grant", `{"id":"%ID%","op":"set","args":{"profile":"dev","var":"K","value":"v"}}`, nil, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fp := newFakeParent(t, []string{c.job})
			b := fp.binding()
			b.Caps = c.caps
			st := &profile.Store{Dir: t.TempDir()}
			if err := st.Save(profile.Profile{Name: "dev", Vars: map[string]string{"OLD": "1"}}); err != nil {
				t.Fatal(err)
			}
			a, err := NewAgent(b, st, nil)
			if err != nil {
				t.Fatal(err)
			}
			a.HostsFile = tempHosts(t)
			if err := a.once(context.Background()); err != nil {
				t.Fatal(err)
			}
			fp.mu.Lock()
			results := append([]Result(nil), fp.results...)
			fp.mu.Unlock()
			if len(results) != 1 || results[0].OK != c.ok {
				t.Fatalf("results: %+v", results)
			}
			dirty := false
			select {
			case <-a.InventoryDirtyCh:
				dirty = true
			default:
			}
			if dirty != c.want {
				t.Fatalf("inventory dirty = %v, want %v", dirty, c.want)
			}
		})
	}
}

// TestInventoryFollowsParentWrite: after a parent write the child uploads its
// inventory again, so the hub's copy (what the panel shows) has the change
// without waiting for the periodic upload.
func TestInventoryFollowsParentWrite(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.inviteCaps(t, "fresh", RoleReadWrite, CapInventory), "")
	if err := c.store.Save(profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}}); err != nil {
		t.Fatal(err)
	}
	c.run(t, e)
	hasVar := func(name string) bool {
		all, err := e.st.LoadInventory()
		if err != nil {
			return false
		}
		for _, p := range all["fresh"].Profiles {
			if p.Name == "dev" && slices.Contains(p.VarNames, name) {
				return true
			}
		}
		return false
	}
	waitFor(t, func() bool { return hasVar("A") }) // the upload on connect
	relayOK(t, e, "fresh", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "ADDED", Value: ptr("v")}})
	waitFor(t, func() bool { return hasVar("ADDED") })
}
