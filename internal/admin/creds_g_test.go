package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
	"golang.org/x/crypto/bcrypt"
)

// Phase G tests of the creds file: the username, the exactly-one-admin
// writes, the recovery-code scan and the admin id (section 9 groups 1 and 9).

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// gWriteRaw writes raw JSON as admin-creds.json.
func gWriteRaw(t *testing.T, dir string, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, credsFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return b
}

// gPreG returns the creds of a file made before phase G: no username and no
// admin id, with the given recovery codes hashed.
func gPreG(t *testing.T, codes ...string) map[string]any {
	t.Helper()
	hash, err := HashPassword("pre-g-password-1")
	if err != nil {
		t.Fatal(err)
	}
	var hashes []string
	for _, c := range codes {
		h, err := bcrypt.GenerateFromPassword([]byte(c), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, string(h))
	}
	return map[string]any{"passwordHash": hash, "totpSecret": "JBSWY3DPEHPK3PXP", "recoveryCodes": hashes, "createdAt": time.Now().UTC()}
}

func gReadFile(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, credsFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// gCountCompares counts the recovery-code bcrypt comparisons.
func gCountCompares(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	prev := compareRecoveryHash
	compareRecoveryHash = func(h, p []byte) error { n.Add(1); return prev(h, p) }
	t.Cleanup(func() { compareRecoveryHash = prev })
	return &n
}

func TestLoadCredsPreGFileReadsAsAdmin(t *testing.T) {
	dir := t.TempDir()
	gWriteRaw(t, dir, gPreG(t, "aaaabbbbccccdddd", "eeeeffffgggghhhh"))
	c, err := LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != DefaultUsername {
		t.Fatalf("username %q, want %q", c.Username, DefaultUsername)
	}
	// LoadCreds never rewrites the file by itself.
	if strings.Contains(string(gReadFile(t, dir)), "username") {
		t.Fatal("LoadCreds rewrote the file")
	}
	// The next write (a recovery login) stores the username it loaded.
	ok, err := ConsumeRecoveryCode(dir, "aaaabbbbccccdddd")
	if err != nil || !ok {
		t.Fatalf("consume: %v %v", ok, err)
	}
	var raw map[string]any
	if err := json.Unmarshal(gReadFile(t, dir), &raw); err != nil {
		t.Fatal(err)
	}
	if raw["username"] != "admin" {
		t.Fatalf("written username %v, want admin", raw["username"])
	}
	// A decoder from before G (no username field) still reads the file.
	var old struct {
		PasswordHash  string    `json:"passwordHash"`
		TOTPSecret    string    `json:"totpSecret"`
		RecoveryCodes []string  `json:"recoveryCodes"`
		CreatedAt     time.Time `json:"createdAt"`
	}
	if err := json.Unmarshal(gReadFile(t, dir), &old); err != nil || old.TOTPSecret == "" || len(old.RecoveryCodes) != 1 {
		t.Fatalf("pre-G decoder: %+v %v", old, err)
	}
}

func TestLoadCredsRefusesAnInvalidUsername(t *testing.T) {
	for _, name := range []string{"Admin", "token:x", "(unknown)", strings.Repeat("a", 33)} {
		dir := t.TempDir()
		m := gPreG(t)
		m["username"] = name
		gWriteRaw(t, dir, m)
		_, err := LoadCreds(dir)
		if err == nil || err.Error() != "admin-creds.json: invalid username (run 'envmgr parent admin init --force')" {
			t.Fatalf("%q: %v", name, err)
		}
		if _, err := CurrentAdminID(dir); err == nil {
			t.Fatalf("%q: CurrentAdminID answered an id", name)
		}
	}
}

func TestInitCredsWritesUsernameAndAdminID(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := InitCreds(dir, "Bad", "testpassword123"); err == nil {
		t.Fatal("an invalid username was accepted")
	}
	if CredsPresent(dir) {
		t.Fatal("a refused init wrote a file")
	}
	codes, c, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 10 || c.Username != "vini" || !hex32.MatchString(c.AdminID) {
		t.Fatalf("creds %+v codes %d", c, len(codes))
	}
	loaded, err := LoadCreds(dir)
	if err != nil || loaded.Username != "vini" || loaded.AdminID != c.AdminID {
		t.Fatalf("loaded %+v %v", loaded, err)
	}
	// Exactly one admin: a second init writes nothing.
	before := gReadFile(t, dir)
	if _, _, err := InitCreds(dir, "other", "testpassword123"); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("second init: %v", err)
	}
	if !bytes.Equal(before, gReadFile(t, dir)) {
		t.Fatal("second init changed the file")
	}
	gNoTemps(t, dir)
}

// gNoTemps fails when a temp file of a creds write was left behind.
func gNoTemps(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), credsFile+".") && strings.HasSuffix(e.Name(), ".tmp") && e.Name() != credsFile+".tmp" {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func TestScanRecoveryCodesVisitsEveryHash(t *testing.T) {
	dir := t.TempDir()
	codes, c, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	before := gReadFile(t, dir)
	n := gCountCompares(t)
	for _, tc := range []struct {
		code string
		want bool
	}{{codes[0], true}, {codes[9], true}, {"zzzzzzzzzzzzzzzz", false}, {"", false},
		// The printed form, as ConsumeRecoveryCode takes it (main's fix).
		{FormatRecoveryCode(codes[1]), true}, {" " + strings.ToUpper(FormatRecoveryCode(codes[2])) + " ", true}} {
		n.Store(0)
		if got := ScanRecoveryCodes(c, tc.code); got != tc.want {
			t.Fatalf("scan %q = %v", tc.code, got)
		}
		if n.Load() != int64(len(c.RecoveryCodes)) {
			t.Fatalf("scan %q made %d comparisons, want %d", tc.code, n.Load(), len(c.RecoveryCodes))
		}
	}
	if ScanRecoveryCodes(nil, codes[0]) {
		t.Fatal("nil creds matched")
	}
	if !bytes.Equal(before, gReadFile(t, dir)) {
		t.Fatal("the scan changed the file")
	}
	// Consume also visits every hash, for a first and a last code.
	n.Store(0)
	if ok, err := ConsumeRecoveryCode(dir, codes[0]); err != nil || !ok {
		t.Fatalf("consume: %v %v", ok, err)
	}
	if n.Load() != 10 {
		t.Fatalf("consume made %d comparisons, want 10", n.Load())
	}
	if ok, err := ConsumeRecoveryCode(dir, codes[0]); err != nil || ok {
		t.Fatalf("a used code was consumed again: %v %v", ok, err)
	}
	after, _ := LoadCreds(dir)
	if after.AdminID != c.AdminID || after.Username != "vini" || len(after.RecoveryCodes) != 9 {
		t.Fatalf("after consume: %+v", after)
	}
}

func TestConsumeRecoveryCodeNeverRecreatesARemovedFile(t *testing.T) {
	dir := t.TempDir()
	codes, _, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	// Removed before the call.
	if err := os.Remove(filepath.Join(dir, credsFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := ConsumeRecoveryCode(dir, codes[0]); !errors.Is(err, ErrCredsNotExist) {
		t.Fatalf("removed file: %v", err)
	}
	if CredsPresent(dir) {
		t.Fatal("the file was recreated")
	}
	// Removed while the codes are compared (before the lock).
	codes, _, err = InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	prev := compareRecoveryHash
	var once sync.Once
	compareRecoveryHash = func(h, p []byte) error {
		once.Do(func() { _ = os.Remove(filepath.Join(dir, credsFile)) })
		return prev(h, p)
	}
	t.Cleanup(func() { compareRecoveryHash = prev })
	if _, err := ConsumeRecoveryCode(dir, codes[3]); !errors.Is(err, ErrCredsNotExist) {
		t.Fatalf("removed during the scan: %v", err)
	}
	if CredsPresent(dir) {
		t.Fatal("the file was recreated")
	}
	// Removed just before the rename, under the lock.
	compareRecoveryHash = prev
	codes, _, err = InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	prevLstat := credsLstat
	credsLstat = func(p string) (fs.FileInfo, error) {
		_ = os.Remove(filepath.Join(dir, credsFile))
		return prevLstat(p)
	}
	t.Cleanup(func() { credsLstat = prevLstat })
	if _, err := ConsumeRecoveryCode(dir, codes[1]); !errors.Is(err, ErrCredsNotExist) {
		t.Fatalf("removed before the rename: %v", err)
	}
	credsLstat = prevLstat
	if CredsPresent(dir) {
		t.Fatal("the file was recreated")
	}
	gNoTemps(t, dir)
}

func TestCreateCredsIgnoresAnOldFixedTempFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, credsFile+".tmp")
	if err := os.WriteFile(old, []byte("garbage from an older envmgr"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &AdminCreds{Username: "vini", PasswordHash: "x", TOTPSecret: "y"}
	if err := CreateCreds(dir, c); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(old); string(b) != "garbage from an older envmgr" {
		t.Fatal("the old temp file was touched")
	}
	if !hex32.MatchString(c.AdminID) {
		t.Fatalf("CreateCreds made no admin id: %q", c.AdminID)
	}
	gNoTemps(t, dir)
}

func TestWriteCredsTempNamesAreRandom(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		p, err := writeCredsTemp(dir, &AdminCreds{Username: "a"})
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(p)
		if !regexp.MustCompile(`^admin-creds\.json\.[0-9a-f]{16}\.tmp$`).MatchString(name) || seen[name] {
			t.Fatalf("temp name %q", name)
		}
		seen[name] = true
		_ = os.Remove(p)
	}
}

// A writer that does not take the lock creates the file between the
// existence check and the publish: os.Link refuses, nothing is replaced.
func TestCreateCredsLinkNeverReplacesAnotherWriter(t *testing.T) {
	dir := t.TempDir()
	other := []byte(`{"username":"other","adminId":"0123456789abcdef0123456789abcdef"}`)
	prev := afterCredsCheck
	afterCredsCheck = func() { _ = os.WriteFile(filepath.Join(dir, credsFile), other, 0o600) }
	t.Cleanup(func() { afterCredsCheck = prev })
	if err := CreateCreds(dir, &AdminCreds{Username: "vini"}); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("CreateCreds: %v", err)
	}
	if !bytes.Equal(gReadFile(t, dir), other) {
		t.Fatal("the other writer's file was replaced")
	}
	gNoTemps(t, dir)
}

func TestCreateCredsRenameFallbackOnlyWithoutHardLinks(t *testing.T) {
	dir := t.TempDir()
	prev := linkFile
	t.Cleanup(func() { linkFile = prev })
	linkFile = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: errLinkUnsupported} }
	c := &AdminCreds{Username: "vini"}
	if err := CreateCreds(dir, c); err != nil {
		t.Fatalf("fallback: %v", err)
	}
	if got, _ := LoadCreds(dir); got == nil || got.AdminID != c.AdminID {
		t.Fatalf("fallback wrote %+v", got)
	}
	gNoTemps(t, dir)

	// The fallback checks presence again just before the rename.
	dir2 := t.TempDir()
	prevHook := afterCredsCheck
	t.Cleanup(func() { afterCredsCheck = prevHook })
	afterCredsCheck = func() { _ = os.WriteFile(filepath.Join(dir2, credsFile), []byte("{}"), 0o600) }
	if err := CreateCreds(dir2, &AdminCreds{Username: "vini"}); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("fallback re-check: %v", err)
	}
	if string(gReadFile(t, dir2)) != "{}" {
		t.Fatal("the fallback replaced a file")
	}
	afterCredsCheck = prevHook

	// Any other link error is returned, nothing is written.
	dir3 := t.TempDir()
	boom := errors.New("boom")
	linkFile = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: boom} }
	if err := CreateCreds(dir3, &AdminCreds{Username: "vini"}); !errors.Is(err, boom) {
		t.Fatalf("other link error: %v", err)
	}
	if CredsPresent(dir3) {
		t.Fatal("a failed link left the file")
	}
	gNoTemps(t, dir3)
}

func TestCreateCredsBusyLock(t *testing.T) {
	dir := t.TempDir()
	unlock, err := filelock.TryLock(filepath.Join(dir, credsLockFile))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	prev := credsLockWait
	credsLockWait = 200 * time.Millisecond
	t.Cleanup(func() { credsLockWait = prev })
	start := time.Now()
	if err := CreateCreds(dir, &AdminCreds{Username: "vini"}); !errors.Is(err, ErrCredsBusy) {
		t.Fatalf("busy: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the busy lock was waited on too long")
	}
	if _, _, err := ReinitCreds(dir, "vini", "testpassword123", false); !errors.Is(err, ErrCredsBusy) {
		t.Fatalf("reinit busy: %v", err)
	}
	if CredsPresent(dir) {
		t.Fatal("a busy write left a file")
	}
}

// Of many concurrent creators exactly one publishes.
func TestCreateCredsExactlyOneOfManyWriters(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	var won, lost atomic.Int64
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := CreateCreds(dir, &AdminCreds{Username: "vini"})
			switch {
			case err == nil:
				won.Add(1)
			case errors.Is(err, ErrAdminExists):
				lost.Add(1)
			default:
				t.Errorf("writer: %v", err)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 || lost.Load() != 7 {
		t.Fatalf("won %d lost %d", won.Load(), lost.Load())
	}
	gNoTemps(t, dir)
}

// ReplaceCreds never leaves a moment without the file.
func TestReplaceCredsKeepsThePathPresent(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := InitCreds(dir, "vini", "testpassword123"); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var missing atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.Lstat(filepath.Join(dir, credsFile)); errors.Is(err, fs.ErrNotExist) {
				missing.Add(1)
			}
		}
	}()
	for i := 0; i < 30; i++ {
		if err := ReplaceCreds(dir, &AdminCreds{Username: "vini"}); err != nil {
			t.Fatalf("replace %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	if missing.Load() != 0 {
		t.Fatalf("the path was missing %d times", missing.Load())
	}
	gNoTemps(t, dir)
}

func TestReinitCredsAdminID(t *testing.T) {
	dir := t.TempDir()
	_, first, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	_, kept, err := ReinitCreds(dir, "vini", "anotherpassword1", true)
	if err != nil || kept.AdminID != first.AdminID {
		t.Fatalf("keep: %v %q %q", err, kept.AdminID, first.AdminID)
	}
	_, fresh, err := ReinitCreds(dir, "newname", "anotherpassword1", false)
	if err != nil || fresh.AdminID == first.AdminID || !hex32.MatchString(fresh.AdminID) {
		t.Fatalf("new: %v %q", err, fresh.AdminID)
	}
	if cur, _ := CurrentAdminID(dir); cur != fresh.AdminID {
		t.Fatalf("current %q, want %q", cur, fresh.AdminID)
	}
	// Keep with an unreadable file: a new id.
	if err := os.WriteFile(filepath.Join(dir, credsFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, repaired, err := ReinitCreds(dir, "vini", "anotherpassword1", true)
	if err != nil || !hex32.MatchString(repaired.AdminID) || repaired.AdminID == fresh.AdminID {
		t.Fatalf("keep over a broken file: %v %q", err, repaired.AdminID)
	}
}

func TestCurrentAdminIDReadsEveryCall(t *testing.T) {
	dir := t.TempDir()
	if _, err := CurrentAdminID(dir); err == nil {
		t.Fatal("no file gave an id")
	}
	gWriteRaw(t, dir, gPreG(t))
	if _, err := CurrentAdminID(dir); err == nil {
		t.Fatal("a file without an id gave an id")
	}
	_ = os.Remove(filepath.Join(dir, credsFile))
	_, c, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	if id, err := CurrentAdminID(dir); err != nil || id != c.AdminID {
		t.Fatalf("id %q %v", id, err)
	}
	// A same-size rewrite within the clock's resolution is seen at once.
	m := map[string]any{}
	_ = json.Unmarshal(gReadFile(t, dir), &m)
	m["adminId"] = strings.Repeat("f", 32)
	gWriteRaw(t, dir, m)
	if id, _ := CurrentAdminID(dir); id != strings.Repeat("f", 32) {
		t.Fatalf("stale id %q", id)
	}
	if err := os.WriteFile(filepath.Join(dir, credsFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CurrentAdminID(dir); err == nil {
		t.Fatal("an undecodable file gave an id")
	}
}

func TestCreateTokenStoresTheAdminID(t *testing.T) {
	dir := t.TempDir()
	exp := time.Now().Add(24 * time.Hour)
	_, unbound, err := CreateToken(dir, "before", []string{"read"}, exp)
	if err != nil || unbound.AdminID != "" {
		t.Fatalf("without an admin: %v %q", err, unbound.AdminID)
	}
	_, c, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	_, bound, err := CreateToken(dir, "after", []string{"read"}, exp)
	if err != nil || bound.AdminID != c.AdminID {
		t.Fatalf("with an admin: %v %q", err, bound.AdminID)
	}
}

// gTokens writes tokens.json with the given records (name -> admin id).
func gTokens(t *testing.T, dir string, recs map[string]string) {
	t.Helper()
	var list []TokenRecord
	for name, id := range recs {
		list = append(list, TokenRecord{Name: name, Prefix: "envmgr_00000", Hash: "h", Scopes: []string{"read"},
			CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC(), AdminID: id})
	}
	b, _ := json.Marshal(list)
	if err := os.WriteFile(filepath.Join(dir, tokensFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func gTokenIDs(t *testing.T, dir string) map[string]string {
	t.Helper()
	list, err := loadTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range list {
		out[r.Name] = r.AdminID
	}
	return out
}

func TestEnsureAdminIDMigratesOnce(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureAdminID(dir); !errors.Is(err, ErrCredsNotExist) {
		t.Fatalf("no file: %v", err)
	}
	if CredsPresent(dir) {
		t.Fatal("EnsureAdminID created a file")
	}
	gWriteRaw(t, dir, gPreG(t))
	gTokens(t, dir, map[string]string{"ci": "", "other": "ffffffffffffffffffffffffffffffff"})
	id, err := EnsureAdminID(dir)
	if err != nil || !hex32.MatchString(id) {
		t.Fatalf("migrate: %q %v", id, err)
	}
	if cur, _ := CurrentAdminID(dir); cur != id {
		t.Fatalf("id not written: %q", cur)
	}
	if got := gTokenIDs(t, dir); got["ci"] != id || got["other"] != "ffffffffffffffffffffffffffffffff" {
		t.Fatalf("binding: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, adminIDMarker)); err != nil {
		t.Fatalf("marker: %v", err)
	}
	// A second run changes nothing.
	credsBefore := gReadFile(t, dir)
	tokensBefore, _ := os.ReadFile(filepath.Join(dir, tokensFile))
	if again, err := EnsureAdminID(dir); err != nil || again != id {
		t.Fatalf("second run: %q %v", again, err)
	}
	tokensAfter, _ := os.ReadFile(filepath.Join(dir, tokensFile))
	if !bytes.Equal(credsBefore, gReadFile(t, dir)) || !bytes.Equal(tokensBefore, tokensAfter) {
		t.Fatal("a second run wrote")
	}
	// A downgrade drops the id and an older envmgr makes an id-less token:
	// the next run makes a new id and binds nothing (the marker).
	m := map[string]any{}
	_ = json.Unmarshal(gReadFile(t, dir), &m)
	delete(m, "adminId")
	gWriteRaw(t, dir, m)
	gTokens(t, dir, map[string]string{"ci": id, "late": ""})
	newID, err := EnsureAdminID(dir)
	if err != nil || newID == id || !hex32.MatchString(newID) {
		t.Fatalf("after downgrade: %q %v", newID, err)
	}
	if got := gTokenIDs(t, dir); got["late"] != "" || got["ci"] != id {
		t.Fatalf("binding after the marker: %v", got)
	}
}

// A creds file made by G (with an id) never binds id-less tokens: a token made
// while no admin existed stays refused.
func TestEnsureAdminIDNeverBindsForAGFile(t *testing.T) {
	dir := t.TempDir()
	gTokens(t, dir, map[string]string{"early": ""})
	_, c, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	if id, err := EnsureAdminID(dir); err != nil || id != c.AdminID {
		t.Fatalf("%q %v", id, err)
	}
	if got := gTokenIDs(t, dir); got["early"] != "" {
		t.Fatalf("an id-less token was bound: %v", got)
	}
}

func TestEnsureAdminIDLeavesAnUndecodableFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, credsFile), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureAdminID(dir); err == nil {
		t.Fatal("no error")
	}
	if string(gReadFile(t, dir)) != "{broken" {
		t.Fatal("the file was touched")
	}
}

func TestEnsureAdminIDFileRemovedWhileWaitingForTheLock(t *testing.T) {
	dir := t.TempDir()
	gWriteRaw(t, dir, gPreG(t))
	unlock, err := filelock.TryLock(filepath.Join(dir, credsLockFile))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := EnsureAdminID(dir); done <- err }()
	time.Sleep(150 * time.Millisecond)
	if err := os.Remove(filepath.Join(dir, credsFile)); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-done; !errors.Is(err, ErrCredsNotExist) {
		t.Fatalf("EnsureAdminID: %v", err)
	}
	if CredsPresent(dir) {
		t.Fatal("the file was recreated")
	}
}

func TestEnsureAdminIDBusyLock(t *testing.T) {
	dir := t.TempDir()
	gWriteRaw(t, dir, gPreG(t))
	unlock, err := filelock.TryLock(filepath.Join(dir, credsLockFile))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	prev := credsLockWait
	credsLockWait = 100 * time.Millisecond
	t.Cleanup(func() { credsLockWait = prev })
	if _, err := EnsureAdminID(dir); !errors.Is(err, ErrCredsBusy) {
		t.Fatalf("busy: %v", err)
	}
}

// The creds lock is released before the token store's lock is taken.
func TestEnsureAdminIDLockOrder(t *testing.T) {
	dir := t.TempDir()
	gWriteRaw(t, dir, gPreG(t))
	gTokens(t, dir, map[string]string{"ci": ""})
	prev := beforeTokenBind
	t.Cleanup(func() { beforeTokenBind = prev })
	called := false
	beforeTokenBind = func() {
		called = true
		unlock, err := filelock.TryLock(filepath.Join(dir, credsLockFile))
		if err != nil {
			t.Errorf("the creds lock is still held before the token bind: %v", err)
			return
		}
		unlock()
		if _, err := os.Stat(filepath.Join(dir, tokensLockFile)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the token store's lock is held already: %v", err)
		}
	}
	if _, err := EnsureAdminID(dir); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("the binding seam never ran")
	}
}

func TestTOTPStepKeptPerAdminID(t *testing.T) {
	sm := NewSessionManager()
	a, err := sm.CreateWithTOTPStepFor("vini", "A", 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sm.CreateWithTOTPStepFor("vini", "A", 100); !errors.Is(err, ErrTOTPStepUsed) {
		t.Fatalf("replay for the same admin: %v", err)
	}
	if sm.ClaimTOTPStep(a.ID, 100) {
		t.Fatal("a re-check reused the login's step")
	}
	// A new admin's first code in the same step is accepted.
	b, err := sm.CreateWithTOTPStepFor("newadmin", "B", 100)
	if err != nil {
		t.Fatalf("new admin, same step: %v", err)
	}
	if b.User != "newadmin" || b.AdminID != "B" {
		t.Fatalf("session %+v", b)
	}
	if _, err := sm.CreateWithTOTPStepFor("newadmin", "B", 100); !errors.Is(err, ErrTOTPStepUsed) {
		t.Fatalf("replay for the new admin: %v", err)
	}
	other, _ := sm.CreateFor("newadmin", "B")
	if sm.ClaimTOTPStep(other.ID, 100) || !sm.ClaimTOTPStep(other.ID, 101) {
		t.Fatal("re-check rule for the new admin")
	}
}

func TestTOTPLabelCleansTheHost(t *testing.T) {
	cases := map[string]string{
		"hub-1":                     "envmgr:vini@hub-1",
		"":                          "envmgr:vini@envmgr",
		"my host/x:y":               "envmgr:vini@my-host-x-y",
		"hé":                        "envmgr:vini@h--",
		"A.b-C9":                    "envmgr:vini@A.b-C9",
		strings.Repeat("x", 40):     "envmgr:vini@" + strings.Repeat("x", 32),
		"a?b#c&secret=AAAA%20" + "": "envmgr:vini@a-b-c-secret-AAAA-20",
	}
	for host, want := range cases {
		if got := TOTPLabel("vini", host); got != want {
			t.Errorf("TOTPLabel(%q) = %q, want %q", host, got, want)
		}
	}
}

// The longest label (a 32-byte username, a hostname cut to 32 bytes) still
// encodes and reads back to exactly the URI.
func TestLongestLabelURIEncodes(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	uri := GenerateQRURI(TOTPLabel("a"+strings.Repeat("b", 31), strings.Repeat("h", 80)), secret)
	if len(uri) > 213 {
		t.Fatalf("URI of %d bytes", len(uri))
	}
	m, err := EncodeQRMatrix(uri)
	if err != nil {
		t.Fatal(err)
	}
	res, err := readQR(m)
	if err != nil || string(res.text) != uri {
		t.Fatalf("read back %q %v, want %q", res.text, err, uri)
	}
}
