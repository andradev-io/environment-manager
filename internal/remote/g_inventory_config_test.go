package remote

// Admin panel phase G, section 4.3 and section 9 group 6 (the child side):
// the inventory's config block, read from the profile, the status file and
// the cache only. The status readers are a stand-in here (fakeStatus); the
// tests at the end use configsrc's real status files and skip until those
// readers exist (branch g/wp-cfglocal).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// configInventory collects the inventory of store and returns it with its
// config blocks by profile name.
func configInventory(t *testing.T, store *profile.Store) (InventoryResult, map[string]*InventoryConfig) {
	t.Helper()
	inv, err := CollectInventory(context.Background(), store, "", "")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*InventoryConfig{}
	for _, p := range inv.Profiles {
		out[p.Name] = p.Config
	}
	return inv, out
}

func putCache(t *testing.T, dir, server, app, env string, vars map[string]string, at time.Time) {
	t.Helper()
	if err := (configsrc.Cache{Dir: dir}).Put(server, app, env, vars, at); err != nil {
		t.Fatal(err)
	}
}

func ptime(t time.Time) *time.Time { return &t }

// A person-set source: server, app, env, setBy local, no needsAccept (even in
// a RemoteWritten profile), the key state from the newer of the app/env and
// server-wide entries (the server-wide one wins a tie), unknown without
// either; the fetch fields from the app/env entry; the names from the cache,
// sorted and filtered; no values anywhere.
func TestInventoryConfigPersonSet(t *testing.T) {
	isolateHome(t)
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	src := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "dev", Vars: map[string]string{"LOCAL": "VALUE-CANARY-local"}, Source: &src, RemoteWritten: true})
	w.save(t, profile.Profile{Name: "plain", Vars: map[string]string{"X": "1"}})

	_, blocks := configInventory(t, w.store)
	if blocks["plain"] != nil {
		t.Fatalf("a profile without source has a block: %+v", blocks["plain"])
	}
	c := blocks["dev"]
	if c == nil || c.Type != "config-server" || c.Server != gServer || c.ServerHidden || c.App != "billing" || c.Env != "dev" || c.SetBy != ConfigSetByLocal || c.NeedsAccept {
		t.Fatalf("block %+v", c)
	}
	if c.KeyState != configsrc.KeyUnknown || c.KeyScope != "" || !c.NoCache || c.RemoteCount != 0 || c.RemoteNames == nil || len(c.RemoteNames) != 0 || c.CachedAt != nil || c.LastOkAt != nil {
		t.Fatalf("no status, no cache: %+v", c)
	}

	now := time.Now().UTC()
	ok, failed := now.Add(-2*time.Hour), now.Add(-time.Hour)
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeApp, KeyAt: now.Add(-time.Minute),
		LastOkAt: &ok, LastError: "server_error", LastErrorAt: &failed})
	putCache(t, w.store.Dir, gServer, "billing", "dev", map[string]string{"ZED": "VALUE-CANARY-z", "ALPHA": "VALUE-CANARY-a", "ENVMGR_X": "v", "PATH": "/evil"}, ok)
	inv, blocks := configInventory(t, w.store)
	c = blocks["dev"]
	if c.KeyState != configsrc.KeyStored || c.KeyScope != configsrc.ScopeApp || c.NoCache || c.RemoteCount != 2 || strings.Join(c.RemoteNames, ",") != "ALPHA,ZED" || c.RemoteNamesCut {
		t.Fatalf("with status and cache: %+v", c)
	}
	if c.LastOkAt == nil || !c.LastOkAt.Equal(ok) || c.LastError != "server_error" || c.LastErrorAt == nil || !c.LastErrorAt.Equal(failed) || c.CachedAt == nil || !c.CachedAt.Equal(ok) {
		t.Fatalf("times: %+v", c)
	}
	raw, _ := json.Marshal(inv)
	if strings.Contains(string(raw), "VALUE-CANARY") || strings.Contains(string(raw), "/evil") {
		t.Fatalf("a value reached the inventory: %s", raw)
	}

	// A newer server-wide stored key wins; an older one does not; a tie goes
	// to the server-wide entry.
	st.setServer(gServer, configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeServer, KeyAt: now})
	if _, b := configInventory(t, w.store); b["dev"].KeyState != configsrc.KeyStored || b["dev"].KeyScope != configsrc.ScopeServer {
		t.Fatalf("newer server-wide: %+v", b["dev"])
	}
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyEnv, KeyAt: now.Add(time.Second)})
	if _, b := configInventory(t, w.store); b["dev"].KeyState != configsrc.KeyEnv || b["dev"].KeyScope != "" {
		t.Fatalf("newer app/env env: %+v", b["dev"])
	}
	st.setServer(gServer, configsrc.Status{Version: 1, KeyState: configsrc.KeyMissing, KeyAt: now.Add(time.Second)})
	if _, b := configInventory(t, w.store); b["dev"].KeyState != configsrc.KeyMissing {
		t.Fatalf("tie, server-wide missing: %+v", b["dev"])
	}
	// Only a server-wide entry.
	st.mu.Lock()
	delete(st.app, configsrc.Account(gServer, "billing", "dev"))
	st.mu.Unlock()
	st.setServer(gServer, configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeServer, KeyAt: now})
	if _, b := configInventory(t, w.store); b["dev"].KeyState != configsrc.KeyStored || b["dev"].KeyScope != configsrc.ScopeServer || b["dev"].LastOkAt != nil {
		t.Fatalf("server-wide only: %+v", b["dev"])
	}
	// A state or scope outside the lists, or an unknown error code, is not
	// sent as it is.
	st.mu.Lock()
	delete(st.server, gServer)
	st.mu.Unlock()
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: "weird", KeyAt: now, LastError: "boom", LastErrorAt: &failed})
	if _, b := configInventory(t, w.store); b["dev"].KeyState != configsrc.KeyUnknown || b["dev"].LastError != "" || b["dev"].LastErrorAt != nil {
		t.Fatalf("garbage status: %+v", b["dev"])
	}
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: "env", KeyAt: now})
	if _, b := configInventory(t, w.store); b["dev"].KeyState != configsrc.KeyStored || b["dev"].KeyScope != "" {
		t.Fatalf("stored with a bad scope: %+v", b["dev"])
	}
}

// A parent-set source: stored (scope app) only with the login record of
// exactly its account, else missing; a server-wide entry is never read for
// it. With the gate closed no cache or status field is sent at all, even
// when a stale cache and status entry of that account exist (filled by the
// person's own, since deleted, profile or a $ENVMGR_CONFIG_API_KEY fetch);
// with the record they appear. needsAccept follows RemoteWritten.
func TestInventoryConfigParentSet(t *testing.T) {
	isolateHome(t)
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	src := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "dev", Source: &src, SourceFromParent: true, RemoteWritten: true})

	now := time.Now().UTC()
	ok := now.Add(-time.Hour)
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyEnv, KeyAt: now, LastOkAt: &ok, LastError: "unauthorized", LastErrorAt: &ok})
	st.setServer(gServer, configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeServer, KeyAt: now})
	st.login(gServer, "", "")           // a server-wide login
	st.login(gServer, "Billing", "dev") // a case variant
	putCache(t, w.store.Dir, gServer, "billing", "dev", map[string]string{"SECRET_NAME": "VALUE-CANARY"}, ok)

	inv, blocks := configInventory(t, w.store)
	c := blocks["dev"]
	if c == nil || c.SetBy != ConfigSetByParent || !c.NeedsAccept || c.Server != gServer || c.KeyState != configsrc.KeyMissing || c.KeyScope != "" {
		t.Fatalf("gate closed: %+v", c)
	}
	if !c.NoCache || c.RemoteCount != 0 || len(c.RemoteNames) != 0 || c.RemoteNames == nil || c.CachedAt != nil || c.LastOkAt != nil || c.LastError != "" || c.LastErrorAt != nil {
		t.Fatalf("gate closed, cache or status leaked: %+v", c)
	}
	raw, _ := json.Marshal(inv)
	if strings.Contains(string(raw), "SECRET_NAME") || strings.Contains(string(raw), "VALUE-CANARY") {
		t.Fatalf("the stale cache leaked: %s", raw)
	}
	if n := st.serverReadCount(); n != 0 {
		t.Fatalf("the server-wide entry was read %d times", n)
	}

	// The record of exactly this account opens the gate.
	st.login(gServer, "billing", "dev")
	_, blocks = configInventory(t, w.store)
	c = blocks["dev"]
	if c.KeyState != configsrc.KeyStored || c.KeyScope != configsrc.ScopeApp || c.NoCache || c.RemoteCount != 1 || strings.Join(c.RemoteNames, ",") != "SECRET_NAME" ||
		c.LastOkAt == nil || c.LastError != "unauthorized" || c.CachedAt == nil {
		t.Fatalf("gate open: %+v", c)
	}
	if n := st.serverReadCount(); n != 0 {
		t.Fatalf("the server-wide entry was read %d times", n)
	}

	// Accepted: no needsAccept.
	p := w.get(t, "dev")
	p.AcceptParentValues()
	w.save(t, p)
	if _, b := configInventory(t, w.store); b["dev"].NeedsAccept {
		t.Fatalf("accepted: %+v", b["dev"])
	}
}

// Child-side bounds: a person-set server longer than 256 bytes, or one with a
// byte outside printable ASCII, is sent as server "" with serverHidden; a
// parent-set server is sent as stored; a remote name of 129 bytes is left out
// but counted, and sets remoteNamesCut; times before 2000 or more than a day
// ahead are left out.
func TestInventoryConfigChildBounds(t *testing.T) {
	isolateHome(t)
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	long := "https://config.example.test/" + strings.Repeat("p", 290)
	norm, err := configsrc.NormalizeServer(long)
	if err != nil || len(norm) <= 256 {
		t.Fatalf("long server %q: %v", norm, err)
	}
	s1 := srcOf(norm, "billing", "dev")
	w.save(t, profile.Profile{Name: "long", Source: &s1})
	if uni, err := configsrc.NormalizeServer("https://bücher.example"); err == nil && strings.ContainsFunc(uni, func(r rune) bool { return r > 0x7e }) {
		s2 := srcOf(uni, "billing", "dev")
		w.save(t, profile.Profile{Name: "unicode", Source: &s2})
	}
	// A parent-set long server (a hand-edited file) goes as stored: the hub
	// marks it configInvalid.
	s3 := srcOf(norm, "billing", "prod")
	w.save(t, profile.Profile{Name: "parentlong", Source: &s3, SourceFromParent: true})

	name129 := "N" + strings.Repeat("a", 128)
	now := time.Now().UTC()
	putCache(t, w.store.Dir, norm, "billing", "dev", map[string]string{"A": "1", name129: "2"}, now)
	st.setApp(norm, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyMissing, KeyAt: now,
		LastOkAt: ptime(time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC)), LastError: "timeout", LastErrorAt: ptime(now.Add(48 * time.Hour))})

	_, blocks := configInventory(t, w.store)
	c := blocks["long"]
	if c.Server != "" || !c.ServerHidden || c.App != "billing" {
		t.Fatalf("long person-set server: %+v", c)
	}
	if c.RemoteCount != 2 || strings.Join(c.RemoteNames, ",") != "A" || !c.RemoteNamesCut {
		t.Fatalf("129-byte name: %+v", c)
	}
	if c.LastOkAt != nil || c.LastErrorAt != nil || c.LastError != "timeout" || c.CachedAt == nil {
		t.Fatalf("time bounds: %+v", c)
	}
	if u := blocks["unicode"]; u != nil && (u.Server != "" || !u.ServerHidden) {
		t.Fatalf("unicode person-set server: %+v", u)
	}
	if c := blocks["parentlong"]; c.Server != norm || c.ServerHidden {
		t.Fatalf("parent-set server: %+v", c)
	}
}

// The names are shared out in name order: at most 500 per profile and 2000
// in one inventory; the rest keep their count only, with remoteNamesCut.
func TestInventoryConfigNameLimits(t *testing.T) {
	isolateHome(t)
	installFakeStatus(t)
	w := newConfigWorld(t)
	vars := make(map[string]string, 510)
	for i := range 510 {
		vars[fmt.Sprintf("V%03d", i)] = "x"
	}
	now := time.Now().UTC()
	for _, n := range []string{"e", "d", "c", "b", "a"} {
		src := srcOf(gServer, "app-"+n, "dev")
		w.save(t, profile.Profile{Name: n, Source: &src})
		putCache(t, w.store.Dir, gServer, "app-"+n, "dev", vars, now)
	}
	small := srcOf(gServer, "small", "dev")
	w.save(t, profile.Profile{Name: "f", Source: &small})
	putCache(t, w.store.Dir, gServer, "small", "dev", map[string]string{"ONE": "1"}, now)

	inv, blocks := configInventory(t, w.store)
	total := 0
	for _, n := range []string{"a", "b", "c", "d"} {
		c := blocks[n]
		if c.RemoteCount != 510 || len(c.RemoteNames) != MaxRemoteNames || !c.RemoteNamesCut || c.RemoteNames[0] != "V000" || c.RemoteNames[499] != "V499" {
			t.Fatalf("%s: count %d, %d names, cut %v", n, c.RemoteCount, len(c.RemoteNames), c.RemoteNamesCut)
		}
		total += len(c.RemoteNames)
	}
	for _, n := range []string{"e", "f"} {
		c := blocks[n]
		if len(c.RemoteNames) != 0 || !c.RemoteNamesCut || c.RemoteCount == 0 || c.NoCache {
			t.Fatalf("%s past the total: %+v", n, c)
		}
	}
	if total != MaxRemoteNamesTotal {
		t.Fatalf("total %d", total)
	}
	if inv.Hash != computeInventoryHash(inv) {
		t.Fatal("hash")
	}
}

// The hash: times within one hour leave it as it is; a new error code, key
// state or name changes it.
func TestInventoryConfigHash(t *testing.T) {
	isolateHome(t)
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	src := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "dev", Source: &src})
	base := time.Now().UTC().Truncate(time.Hour).Add(-3 * time.Hour)
	at := func(m int) *time.Time { return ptime(base.Add(time.Duration(m) * time.Minute)) }
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeApp, KeyAt: base, LastOkAt: at(1)})
	putCache(t, w.store.Dir, gServer, "billing", "dev", map[string]string{"A": "1"}, *at(1))
	h0, _ := configInventory(t, w.store)
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeApp, KeyAt: base, LastOkAt: at(50)})
	putCache(t, w.store.Dir, gServer, "billing", "dev", map[string]string{"A": "1"}, *at(50))
	h1, _ := configInventory(t, w.store)
	if h0.Hash != h1.Hash {
		t.Fatal("times within the hour changed the hash")
	}
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeApp, KeyAt: base, LastOkAt: at(50), LastError: "timeout", LastErrorAt: at(51)})
	h2, _ := configInventory(t, w.store)
	st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyMissing, KeyAt: base, LastOkAt: at(50), LastError: "timeout", LastErrorAt: at(51)})
	h3, _ := configInventory(t, w.store)
	putCache(t, w.store.Dir, gServer, "billing", "dev", map[string]string{"A": "1", "B": "2"}, *at(50))
	h4, _ := configInventory(t, w.store)
	seen := map[string]bool{h1.Hash: true}
	for i, h := range []string{h2.Hash, h3.Hash, h4.Hash} {
		if seen[h] {
			t.Fatalf("change %d left the hash as it was", i)
		}
		seen[h] = true
	}
}

// withoutConfig removes every block (and a stray configInvalid), sets the
// hash again and says whether there was one.
func TestWithoutConfig(t *testing.T) {
	inv := InventoryResult{Profiles: []InventoryProfile{{Name: "a", Config: &InventoryConfig{Type: "config-server"}}, {Name: "b", ConfigInvalid: true}, {Name: "c"}}}
	inv.Hash = "old"
	if !withoutConfig(&inv) {
		t.Fatal("no block found")
	}
	for _, p := range inv.Profiles {
		if p.Config != nil || p.ConfigInvalid {
			t.Fatalf("left %+v", p)
		}
	}
	if inv.Hash != computeInventoryHash(inv) {
		t.Fatal("hash not set again")
	}
	if withoutConfig(&inv) || withoutConfig(nil) {
		t.Fatal("a second removal found a block")
	}
}

// realStatus skips the test until configsrc's status files exist (the C0
// stubs record nothing): it records a login for a probe account and reads it
// back.
func realStatus(t *testing.T, dir string) {
	t.Helper()
	if err := configsrc.RecordLogin(dir, "https://probe.example.test", "probe", "probe", time.Now(), 2*time.Second); err != nil || !configsrc.LoginRecorded(dir, "https://probe.example.test", "probe", "probe") {
		t.Skip("needs configsrc's status files (branch g/wp-cfglocal)")
	}
}

// With configsrc's real status files under the envmgr home (t.Store.Dir):
// a login recorded for exactly the account opens the gate of a parent-set
// source, with its fetch fields; a person-set source reads the observed key
// state; a person-set activation answered by $ENVMGR_CONFIG_API_KEY or the
// server-wide key leaves the parent-set source at stored.
func TestInventoryConfigRealStatusFiles(t *testing.T) {
	isolateHome(t)
	w := newConfigWorld(t)
	realStatus(t, w.store.Dir)
	dir := w.store.Dir
	ps := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "parent", Source: &ps, SourceFromParent: true})
	ls := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "mine", Source: &ls})
	now := time.Now().UTC()

	if _, b := configInventory(t, w.store); b["parent"].KeyState != configsrc.KeyMissing || !b["parent"].NoCache || b["mine"].KeyState != configsrc.KeyUnknown {
		t.Fatalf("no files: %+v %+v", b["parent"], b["mine"])
	}
	if err := configsrc.RecordLogin(dir, gServer, "", "", now, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, b := configInventory(t, w.store); b["parent"].KeyState != configsrc.KeyMissing || b["mine"].KeyState != configsrc.KeyStored || b["mine"].KeyScope != configsrc.ScopeServer {
		t.Fatalf("server-wide login: %+v %+v", b["parent"], b["mine"])
	}
	if err := configsrc.RecordLogin(dir, gServer, "billing", "dev", now.Add(time.Second), 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := configsrc.RecordFetch(dir, gServer, "billing", "dev", now.Add(2*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	putCache(t, dir, gServer, "billing", "dev", map[string]string{"A": "1"}, now)
	_, b := configInventory(t, w.store)
	if c := b["parent"]; c.KeyState != configsrc.KeyStored || c.KeyScope != configsrc.ScopeApp || c.NoCache || c.LastOkAt == nil || c.RemoteCount != 1 {
		t.Fatalf("exact login: %+v", c)
	}
	// Observed state from a person-set activation does not move the gate.
	if err := configsrc.RecordKey(dir, gServer, "billing", "dev", configsrc.KeyEnv, "", now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	_, b = configInventory(t, w.store)
	if b["parent"].KeyState != configsrc.KeyStored || b["mine"].KeyState != configsrc.KeyEnv {
		t.Fatalf("after an env activation: %+v %+v", b["parent"], b["mine"])
	}
	// The attach answer reads the same record.
	res := ExecuteJob(w.rw(), attachJob("other", gServer, "billing", "dev"))
	if !res.OK || res.Config == nil || res.Config.KeyState != configsrc.KeyStored {
		t.Fatalf("attach answer: %+v", res)
	}
	if err := configsrc.ClearLogin(dir, gServer, "billing", "dev", now.Add(4*time.Second), 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, b := configInventory(t, w.store); b["parent"].KeyState != configsrc.KeyMissing || !b["parent"].NoCache {
		t.Fatalf("after logout: %+v", b["parent"])
	}
}
