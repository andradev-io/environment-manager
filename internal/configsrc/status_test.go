package configsrc

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
)

const (
	stServer = "https://a.test"
	stApp    = "billing"
	stEnv    = "dev"
)

var stAt = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

func readOK(t *testing.T, dir, server, app, env string) Status {
	t.Helper()
	st, ok := ReadStatus(dir, server, app, env)
	if !ok {
		t.Fatalf("no status for %s %s/%s", server, app, env)
	}
	return st
}

func statusFiles(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "cache", "config", "*"+statusSuffix))
	return m
}

func TestStatusFileNameAndMode(t *testing.T) {
	dir := t.TempDir()
	if err := RecordKey(dir, stServer, stApp, stEnv, KeyStored, ScopeApp, stAt); err != nil {
		t.Fatal(err)
	}
	files := statusFiles(t, dir)
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	base := filepath.Base(files[0])
	if len(base) != 16+len(statusSuffix) || base != statusBase(Account(stServer, stApp, stEnv))+statusSuffix {
		t.Fatalf("name %q", base)
	}
	if cache := (Cache{Dir: dir}).path(stServer, stApp, stEnv); filepath.Base(cache) == base || strings.TrimSuffix(base, statusSuffix)+".json" == filepath.Base(cache) {
		t.Fatalf("status and cache names collide: %s %s", base, cache)
	}
	if fi, err := os.Stat(files[0]); err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("mode %v %v", fi.Mode(), err)
	}
	b, _ := os.ReadFile(files[0])
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil || raw["version"] != float64(1) || raw["account"] != stServer+"|billing/dev" {
		t.Fatalf("file %s", b)
	}
}

func TestRecordKeyAndFetchNeverTouchTheLogin(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	st := readOK(t, dir, stServer, stApp, stEnv)
	if st.LoginAt == nil || !st.LoginAt.Equal(stAt) || st.LoginScope != ScopeApp || st.KeyState != KeyStored || st.KeyScope != ScopeApp {
		t.Fatalf("after login %+v", st)
	}
	later := stAt.Add(time.Hour)
	for _, w := range []func() error{
		func() error { return RecordKey(dir, stServer, stApp, stEnv, KeyEnv, ScopeApp, later) },
		func() error { return RecordKey(dir, stServer, stApp, stEnv, KeyMissing, "", later) },
		func() error { return RecordKey(dir, stServer, stApp, stEnv, KeyStored, ScopeServer, later) },
		func() error { return RecordFetch(dir, stServer, stApp, stEnv, later, "unauthorized") },
		func() error { return RecordFetch(dir, stServer, stApp, stEnv, later, "") },
	} {
		if err := w(); err != nil {
			t.Fatal(err)
		}
		if !LoginRecorded(dir, stServer, stApp, stEnv) {
			t.Fatal("an observed write closed the gate")
		}
	}
	st = readOK(t, dir, stServer, stApp, stEnv)
	if st.KeyState != KeyStored || st.KeyScope != ScopeServer || st.LastOkAt == nil || st.LastError != "" || st.LastErrorAt != nil {
		t.Fatalf("observed %+v", st)
	}
	if err := RecordKey(dir, stServer, stApp, stEnv, KeyEnv, ScopeApp, later); err != nil {
		t.Fatal(err)
	}
	if st = readOK(t, dir, stServer, stApp, stEnv); st.KeyScope != "" {
		t.Fatalf("env state stored a scope: %+v", st)
	}
}

func TestRecordFetchKeepsLastOk(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(RecordFetch(dir, stServer, stApp, stEnv, stAt, ""))
	must(RecordFetch(dir, stServer, stApp, stEnv, stAt.Add(time.Minute), "server_error"))
	st := readOK(t, dir, stServer, stApp, stEnv)
	if st.LastOkAt == nil || !st.LastOkAt.Equal(stAt) || st.LastError != "server_error" || st.LastErrorAt == nil {
		t.Fatalf("%+v", st)
	}
	if err := RecordFetch(dir, stServer, stApp, stEnv, stAt, "not_accepted"); err == nil {
		t.Fatal("an unknown code was recorded")
	}
	if err := RecordKey(dir, stServer, stApp, stEnv, "found", "", stAt); err == nil {
		t.Fatal("an unknown state was recorded")
	}
	if err := RecordKey(dir, stServer, stApp, stEnv, KeyStored, "", stAt); err == nil {
		t.Fatal("stored without a scope was recorded")
	}
}

func TestStatusHoldsNoKey(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(statusFiles(t, dir)[0])
	for _, field := range []string{"key\"", "value", "apiKey"} {
		if strings.Contains(string(b), field) {
			t.Fatalf("status holds %q: %s", field, b)
		}
	}
}

func TestServerWideLoginNeverOpensTheGate(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, "", "", stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	sw, ok := ReadServerStatus(dir, stServer)
	if !ok || sw.LoginScope != ScopeServer || sw.Account != stServer || sw.KeyScope != ScopeServer {
		t.Fatalf("server-wide %+v %v", sw, ok)
	}
	if _, ok := ReadStatus(dir, stServer, stApp, stEnv); ok {
		t.Fatal("the app/env entry was written")
	}
	if LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("a server-wide login opened an app/env gate")
	}
}

func TestClearLoginClosesTheGate(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	if !LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("gate closed after login")
	}
	if err := ClearLogin(dir, stServer, stApp, stEnv, stAt.Add(time.Hour), time.Second); err != nil {
		t.Fatal(err)
	}
	st := readOK(t, dir, stServer, stApp, stEnv)
	if st.LoginAt != nil || st.LoginScope != "" || st.KeyState != KeyMissing || LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatalf("after logout %+v", st)
	}
}

func TestReadStatusRefusesOtherAccountsAndVersions(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	path := statusFiles(t, dir)[0]
	orig, _ := os.ReadFile(path)
	write := func(mutate func(map[string]any)) {
		var m map[string]any
		_ = json.Unmarshal(orig, &m)
		mutate(m)
		b, _ := json.Marshal(m)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, mutate := range map[string]func(map[string]any){
		"other account": func(m map[string]any) { m["account"] = stServer + "|other/dev" },
		"case variant":  func(m map[string]any) { m["account"] = stServer + "|Billing/dev" },
		"version 2":     func(m map[string]any) { m["version"] = 2 },
		"version 0":     func(m map[string]any) { m["version"] = 0 },
		"app scope gone": func(m map[string]any) {
			m["loginScope"] = ScopeServer
		},
	} {
		write(mutate)
		if name != "app scope gone" {
			if _, ok := ReadStatus(dir, stServer, stApp, stEnv); ok {
				t.Errorf("%s: read", name)
			}
		}
		if LoginRecorded(dir, stServer, stApp, stEnv) {
			t.Errorf("%s: gate open", name)
		}
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadStatus(dir, stServer, stApp, stEnv); ok || LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("a broken file was read")
	}
	// A newer envmgr's entry is left alone by a writer.
	write(func(m map[string]any) { m["version"] = 2 })
	if err := RecordKey(dir, stServer, stApp, stEnv, KeyMissing, "", stAt); err == nil {
		t.Fatal("a newer entry was overwritten")
	}
}

// The gate compares the account byte for byte: case variants of the server
// path, app or env never open it.
func TestLoginRecordedIsExact(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	if !LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("gate closed")
	}
	for _, c := range [][3]string{
		{stServer, "Billing", stEnv}, {stServer, stApp, "DEV"}, {stServer + "/X", stApp, stEnv},
		{"https://A.test", stApp, stEnv}, {stServer, "", ""}, {"", stApp, stEnv},
	} {
		if LoginRecorded(dir, c[0], c[1], c[2]) {
			t.Errorf("gate open for %v", c)
		}
	}
	if LoginRecorded("", stServer, stApp, stEnv) {
		t.Error("gate open without a home")
	}
}

// Decision G3-22: login records for two spellings that share one Windows
// Credential Manager target close both gates until one is removed.
func TestLoginRecordedCaseVariantsCloseBoth(t *testing.T) {
	dir := t.TempDir()
	for _, app := range []string{"billing", "Billing"} {
		if err := RecordLogin(dir, stServer, app, stEnv, stAt, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if LoginRecorded(dir, stServer, "billing", stEnv) || LoginRecorded(dir, stServer, "Billing", stEnv) {
		t.Fatal("a gate is open with two case variants recorded")
	}
	// An observed-only entry of a case variant (no login) does not close it.
	if err := RecordKey(dir, stServer, "BILLING", stEnv, KeyEnv, "", stAt); err != nil {
		t.Fatal(err)
	}
	if err := ClearLogin(dir, stServer, "Billing", stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	if !LoginRecorded(dir, stServer, "billing", stEnv) || LoginRecorded(dir, stServer, "Billing", stEnv) {
		t.Fatal("after logout of one spelling the other's gate should open")
	}
}

func TestLoginRecordedFailsClosedOnTooManyEntries(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	sd := filepath.Join(dir, "cache", "config")
	for i := 0; i < maxStatusEntries; i++ {
		if err := os.WriteFile(filepath.Join(sd, fmt.Sprintf("%016x%s", i, statusSuffix)), []byte(`{"version":1,"account":"x"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("gate open with more than 1000 entries")
	}
	_ = os.Remove(filepath.Join(sd, fmt.Sprintf("%016x%s", 0, statusSuffix)))
	if !LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("gate closed with 1000 entries")
	}
}

func holdLock(t *testing.T, dir, account string) func() {
	t.Helper()
	sd := filepath.Join(dir, "cache", "config")
	if err := os.MkdirAll(sd, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := filelock.TryLock(filepath.Join(sd, statusBase(account)+statusLockSuffix))
	if err != nil {
		t.Fatal(err)
	}
	return unlock
}

func TestBusyEntryLock(t *testing.T) {
	dir := t.TempDir()
	unlock := holdLock(t, dir, Account(stServer, stApp, stEnv))
	begin := time.Now()
	if err := RecordKey(dir, stServer, stApp, stEnv, KeyMissing, "", stAt); !errors.Is(err, ErrStatusBusy) {
		t.Fatalf("RecordKey %v", err)
	}
	if err := RecordFetch(dir, stServer, stApp, stEnv, stAt, ""); !errors.Is(err, ErrStatusBusy) {
		t.Fatalf("RecordFetch %v", err)
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Fatalf("waited %s", d)
	}
	// A login waits for the lock and then records.
	go func() { time.Sleep(300 * time.Millisecond); unlock() }()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if !LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("login lost")
	}
}

// A login racing activations' records is never lost.
func TestLoginSurvivesConcurrentRecords(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = RecordFetch(dir, stServer, stApp, stEnv, stAt, "")
				_ = RecordKey(dir, stServer, stApp, stEnv, KeyEnv, "", stAt)
			}
		}(i)
	}
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if !LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("login record lost")
	}
}

// Account is injective over valid (server, app, env) triples, server-wide
// ones included, and NormalizeServer refuses a '|'.
func TestAccountIsInjective(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	const segChars = "abcAB09._-"
	seg := func() string {
		n := 1 + rng.Intn(4)
		b := []byte{"aB0"[rng.Intn(3)]}
		for i := 1; i < n; i++ {
			b = append(b, segChars[rng.Intn(len(segChars))])
		}
		return string(b)
	}
	servers := []string{"https://a.test", "https://a.test/x", "https://a.test/x/billing", "http://127.0.0.1:8080", "https://a.test/b%7Cc", "https://a.test/billing/dev"}
	seen := map[string][3]string{}
	for i := 0; i < 5000; i++ {
		raw := servers[rng.Intn(len(servers))]
		if rng.Intn(3) == 0 {
			raw += "/" + seg()
		}
		server, err := NormalizeServer(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		app, env := "", ""
		if rng.Intn(4) != 0 {
			app, env = seg(), seg()
		}
		tr := [3]string{server, app, env}
		acct := Account(server, app, env)
		if prev, ok := seen[acct]; ok && prev != tr {
			t.Fatalf("%v and %v share %q", prev, tr, acct)
		}
		seen[acct] = tr
	}
	for _, bad := range []string{"https://a.test|x", "https://a.test/a|b", "https://a|b.test"} {
		if _, err := NormalizeServer(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Regression (fix round 1, F2): an entry of version 0 is unusable; a write
// starts it afresh instead of promoting it, so a login record in it never
// becomes an open gate.
func TestVersionZeroEntryIsNotPromoted(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLogin(dir, stServer, stApp, stEnv, stAt, time.Second); err != nil {
		t.Fatal(err)
	}
	path := statusPath(dir, Account(stServer, stApp, stEnv))
	b, _ := os.ReadFile(path)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["version"] = 0
	b, _ = json.Marshal(m)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("a version 0 entry opened the gate")
	}
	if err := RecordKey(dir, stServer, stApp, stEnv, KeyEnv, "", stAt); err != nil {
		t.Fatal(err)
	}
	if LoginRecorded(dir, stServer, stApp, stEnv) {
		t.Fatal("RecordKey promoted a version 0 entry with its login record")
	}
	if st := readOK(t, dir, stServer, stApp, stEnv); st.LoginAt != nil || st.KeyState != KeyEnv || st.Version != StatusVersion {
		t.Fatalf("%+v", st)
	}
}

// A status file is written like the cache (design 4.2): a new temporary file
// with a random name, created exclusively with mode 0600, then renamed. A
// hard link or a file planted at the old fixed name `<entry>.tmp` is never
// written through nor lends its mode.
func TestStatusWriteUsesExclusiveTemp(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(statusDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	path := statusPath(dir, Account(stServer, stApp, stEnv))
	fixed := path + ".tmp"
	linked := os.Link(victim, fixed) == nil
	if !linked {
		// No hard links here: a world-readable file at the fixed name.
		if err := os.WriteFile(fixed, []byte("planted"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordFetch(dir, stServer, stApp, stEnv, stAt, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "precious" {
		t.Fatalf("written through the planted link: %q", b)
	}
	if _, err := os.Stat(fixed); err != nil {
		t.Fatalf("the planted file was used: %v", err)
	}
	if os.PathSeparator == '/' {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v %v", fi.Mode(), err)
		}
	}
	readOK(t, dir, stServer, stApp, stEnv)
	tmps, _ := filepath.Glob(path + ".*.tmp")
	if len(tmps) != 0 {
		t.Fatalf("temporary files left: %v", tmps)
	}
}

// A rename that fails (a folder holding a file where the entry goes) removes
// its temporary file.
func TestStatusWriteRemovesTempOnFailure(t *testing.T) {
	dir := t.TempDir()
	blocked := statusPath(dir, Account(stServer, stApp, "prod"))
	if err := os.MkdirAll(filepath.Join(blocked, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStatusFile(statusDir(dir), blocked, []byte("{}")); err == nil {
		t.Fatal("wrote over a folder")
	}
	if tmps, _ := filepath.Glob(blocked + ".*.tmp"); len(tmps) != 0 {
		t.Fatalf("temporary files left after a failed rename: %v", tmps)
	}
}

// KeyStateOf, the rule of design 4.3 shared by the inventory and `profile
// show`: the newer entry by KeyAt, the server-wide one winning a tie.
func TestKeyStateOf(t *testing.T) {
	t0 := stAt
	app := func(state, scope string, at time.Time) Status {
		return Status{KeyState: state, KeyScope: scope, KeyAt: at}
	}
	for _, c := range []struct {
		name         string
		a            Status
		okA          bool
		s            Status
		okS          bool
		state, scope string
	}{
		{"neither", Status{}, false, Status{}, false, KeyUnknown, ""},
		{"app only", app(KeyStored, ScopeApp, t0), true, Status{}, false, KeyStored, ScopeApp},
		{"server only", Status{}, false, app(KeyStored, ScopeServer, t0), true, KeyStored, ScopeServer},
		{"server newer", app(KeyMissing, "", t0), true, app(KeyStored, ScopeServer, t0.Add(time.Second)), true, KeyStored, ScopeServer},
		{"app newer", app(KeyMissing, "", t0.Add(time.Second)), true, app(KeyStored, ScopeServer, t0), true, KeyMissing, ""},
		{"tie", app(KeyEnv, "", t0), true, app(KeyMissing, "", t0), true, KeyMissing, ""},
		{"server holds no state", app(KeyEnv, "", t0), true, app("", "", t0.Add(time.Second)), true, KeyEnv, ""},
		{"odd state", app("bogus", "", t0), true, Status{}, false, KeyUnknown, ""},
		{"odd scope", app(KeyStored, "bogus", t0), true, Status{}, false, KeyStored, ""},
	} {
		if state, scope := KeyStateOf(c.a, c.okA, c.s, c.okS); state != c.state || scope != c.scope {
			t.Errorf("%s: %q %q, want %q %q", c.name, state, scope, c.state, c.scope)
		}
	}
}
