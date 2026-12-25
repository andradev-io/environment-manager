package parent

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// Phase G tests of `envmgr parent admin init` (sections 2.3 and 15.11) and
// of `parent token create` refusing without an admin.

const initPassword = "init-password-123"

// fakeInit is a scripted person at admin init: lines for the username
// question, secrets for the password questions.
type fakeInit struct {
	terminal bool
	lines    []string
	secrets  []string
	asked    []string
	onSecret func(n int) // called before the n-th secret is answered (1-based)
	nSecret  int
	uri      string
}

func (f *fakeInit) install(t *testing.T) {
	t.Helper()
	prevIO, prevQR := newAdminInitIO, renderAdminQR
	newAdminInitIO = func(io.Writer) adminInitIO {
		return adminInitIO{
			terminal: f.terminal,
			readLine: func(_ stdctx.Context, text string) (string, error) {
				f.asked = append(f.asked, text)
				if len(f.lines) == 0 {
					return "", io.EOF
				}
				l := f.lines[0]
				f.lines = f.lines[1:]
				return l, nil
			},
			readSecret: func(_ stdctx.Context, text string) (string, error) {
				f.asked = append(f.asked, text)
				f.nSecret++
				if f.onSecret != nil {
					f.onSecret(f.nSecret)
				}
				if len(f.secrets) == 0 {
					return "", io.EOF
				}
				s := f.secrets[0]
				f.secrets = f.secrets[1:]
				return s, nil
			},
			hostname: func() (string, error) { return "hub 1", nil },
		}
	}
	renderAdminQR = func(_ io.Writer, uri string) error { f.uri = uri; return nil }
	t.Cleanup(func() { newAdminInitIO, renderAdminQR = prevIO, prevQR })
}

func newFakeInit(t *testing.T, terminal bool, lines ...string) *fakeInit {
	t.Helper()
	f := &fakeInit{terminal: terminal, lines: lines, secrets: []string{initPassword, initPassword}}
	f.install(t)
	return f
}

// initHome sets a temp ENVMGR_HOME and returns the hub's parent dir.
func initHome(t *testing.T) string {
	t.Helper()
	t.Setenv("ENVMGR_HOME", t.TempDir())
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadCreds(t *testing.T, dir string) *admin.AdminCreds {
	t.Helper()
	c, err := admin.LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAdminInitUsernameFlag(t *testing.T) {
	dir := initHome(t)
	f := newFakeInit(t, false)
	if _, _, err := run(t, "parent", "admin", "init", "--username", "Bad Name"); err == nil || !strings.Contains(err.Error(), "username must be 1-32 characters") {
		t.Fatalf("invalid --username: %v", err)
	}
	if len(f.asked) != 0 || admin.CredsPresent(dir) {
		t.Fatalf("an invalid --username asked %v or wrote a file", f.asked)
	}
	_, stderr, err := run(t, "parent", "admin", "init", "--username", "vini")
	if err != nil {
		t.Fatalf("init: %v (%s)", err, stderr)
	}
	c := loadCreds(t, dir)
	if c.Username != "vini" || c.AdminID == "" {
		t.Fatalf("creds %+v", c)
	}
	if !strings.HasPrefix(f.uri, "otpauth://totp/envmgr:vini@hub-1?") {
		t.Fatalf("QR URI %q", f.uri)
	}
	for _, want := range []string{"Sign in to the panel as vini.", "Or type this secret into the app: " + c.TOTPSecret} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("output %q lacks %q", stderr, want)
		}
	}
}

func TestAdminInitUsernameQuestion(t *testing.T) {
	// Empty answer: the default.
	dir := initHome(t)
	f := newFakeInit(t, true, "")
	if _, stderr, err := run(t, "parent", "admin", "init"); err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	if loadCreds(t, dir).Username != "admin" || f.asked[0] != "Admin username [admin]: " {
		t.Fatalf("asked %v", f.asked)
	}
	// Invalid answers are asked again, then a valid one is taken.
	dir = initHome(t)
	newFakeInit(t, true, "Bad", "also bad", "vini")
	_, stderr, err := run(t, "parent", "admin", "init")
	if err != nil || loadCreds(t, dir).Username != "vini" || strings.Count(stderr, "username must be 1-32 characters") != 2 {
		t.Fatalf("retry: %v %q", err, stderr)
	}
	// Three invalid answers: exit 1 before any password question.
	dir = initHome(t)
	f = newFakeInit(t, true, "Bad", "Worse", "Worst", "vini")
	if _, _, err := run(t, "parent", "admin", "init"); err == nil || !strings.Contains(err.Error(), "username must be 1-32 characters") {
		t.Fatalf("three invalid answers: %v", err)
	}
	if f.nSecret != 0 || admin.CredsPresent(dir) {
		t.Fatal("asked for a password or wrote a file after three invalid usernames")
	}
	// No terminal and no flag: admin, without a question.
	dir = initHome(t)
	f = newFakeInit(t, false, "vini")
	if _, _, err := run(t, "parent", "admin", "init"); err != nil {
		t.Fatal(err)
	}
	if loadCreds(t, dir).Username != "admin" || len(f.lines) != 1 {
		t.Fatal("a non-terminal init asked for a username")
	}
}

func TestAdminInitRefusesAnExistingAdmin(t *testing.T) {
	dir := initHome(t)
	newFakeInit(t, false)
	if _, _, err := admin.InitCreds(dir, "vini", initPassword); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "admin-creds.json"))
	_, _, err := run(t, "parent", "admin", "init")
	if err == nil || err.Error() != "admin credentials already exist at "+dir+"; use --force to replace them (stop the hub first)" {
		t.Fatalf("existing admin: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "admin-creds.json"))
	if string(before) != string(after) {
		t.Fatal("the file changed")
	}
	if _, _, err := run(t, "parent", "admin", "init", "--keep-tokens-and-webhooks"); err == nil || !strings.Contains(err.Error(), "needs --force") {
		t.Fatalf("keep without force: %v", err)
	}
}

func TestAdminInitPasswordRule(t *testing.T) {
	dir := initHome(t)
	f := newFakeInit(t, false)
	f.secrets = []string{"short"}
	if _, _, err := run(t, "parent", "admin", "init"); err == nil || err.Error() != "password must be at least 12 characters" {
		t.Fatalf("short password: %v", err)
	}
	f.secrets = []string{initPassword, initPassword + "x"}
	if _, _, err := run(t, "parent", "admin", "init"); err == nil || err.Error() != "passwords do not match" {
		t.Fatalf("mismatch: %v", err)
	}
	if admin.CredsPresent(dir) {
		t.Fatal("a refused init wrote a file")
	}
}

// fakeRunningHub records the test process as a running hub of dir.
func fakeRunningHub(t *testing.T, dir string) {
	t.Helper()
	b, _ := json.Marshal(agent.AdminInfo{Addr: "127.0.0.1:1", PID: os.Getpid()})
	if err := os.WriteFile(filepath.Join(dir, "admin.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAdminInitBesideARunningHub(t *testing.T) {
	dir := initHome(t)
	fakeRunningHub(t, dir)
	newFakeInit(t, false)
	_, stderr, err := run(t, "parent", "admin", "init")
	if err != nil {
		t.Fatalf("init beside a hub: %v", err)
	}
	if !strings.Contains(stderr, "A hub is running; its setup page closes when the admin is written.") || !admin.CredsPresent(dir) {
		t.Fatalf("output %q", stderr)
	}
	// --force still refuses while a hub runs.
	newFakeInit(t, false)
	if _, _, err := run(t, "parent", "admin", "init", "--force"); err == nil || !strings.Contains(err.Error(), "a hub is running") {
		t.Fatalf("--force beside a hub: %v", err)
	}
}

// The setup page (or another init) wins while the person types: nothing is
// written.
func TestAdminInitLosesTheRace(t *testing.T) {
	dir := initHome(t)
	f := newFakeInit(t, false)
	var other *admin.AdminCreds
	f.onSecret = func(n int) {
		if n == 2 {
			var err error
			if _, other, err = admin.InitCreds(dir, "setuppage", "setup-password-1"); err != nil {
				t.Error(err)
			}
		}
	}
	_, _, err := run(t, "parent", "admin", "init")
	if err == nil || err.Error() != "an admin was created while you typed (by the setup page or another admin init); nothing was written" {
		t.Fatalf("race: %v", err)
	}
	if c := loadCreds(t, dir); c.Username != "setuppage" || c.AdminID != other.AdminID {
		t.Fatalf("the winner's file was changed: %+v", c)
	}
}

// seedEarlierAdmin writes an admin with a bound token, an id-less token and
// two webhook subscriptions.
func seedEarlierAdmin(t *testing.T, dir string) (oldID string) {
	t.Helper()
	_, c, err := admin.InitCreds(dir, "old", initPassword)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(24 * time.Hour)
	if _, _, err := admin.CreateToken(dir, "bound", []string{"read"}, exp); err != nil {
		t.Fatal(err)
	}
	writeTokenRecord(t, dir, "idless", "")
	st := webhooks.NewStore(dir)
	for _, n := range []string{"one", "two"} {
		if _, _, err := st.AddSubscription(n, "https://example.com/hook-"+n, []string{"admin.login_failed"}); err != nil {
			t.Fatal(err)
		}
	}
	return c.AdminID
}

// writeTokenRecord adds a token record with the given admin id straight to
// tokens.json (what an older envmgr would leave).
func writeTokenRecord(t *testing.T, dir, name, adminID string) {
	t.Helper()
	recs, err := admin.ListTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	recs = append(recs, admin.TokenRecord{Name: name, Prefix: "envmgr_00000", Hash: "h", Scopes: []string{"read"},
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC(), AdminID: adminID})
	b, _ := json.Marshal(recs)
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func subscriptionCount(t *testing.T, dir string) int {
	t.Helper()
	subs, err := webhooks.NewStore(dir).ListSubscriptions()
	if err != nil {
		t.Fatal(err)
	}
	return len(subs)
}

func TestAdminInitForceNewAdminCleansUp(t *testing.T) {
	dir := initHome(t)
	oldID := seedEarlierAdmin(t, dir)
	newFakeInit(t, false)
	_, stderr, err := run(t, "parent", "admin", "init", "--force", "--username", "fresh")
	if err != nil {
		t.Fatalf("--force: %v (%s)", err, stderr)
	}
	c := loadCreds(t, dir)
	if c.Username != "fresh" || c.AdminID == oldID || c.AdminID == "" {
		t.Fatalf("creds %+v", c)
	}
	if recs, _ := admin.ListTokens(dir); len(recs) != 0 {
		t.Fatalf("tokens left: %+v", recs)
	}
	if n := subscriptionCount(t, dir); n != 0 {
		t.Fatalf("%d subscriptions left", n)
	}
	if !strings.Contains(stderr, "Earlier admin's API tokens revoked: 2. Webhook subscriptions removed: 2.") {
		t.Fatalf("output %q", stderr)
	}
}

func TestAdminInitForceCleanupFailure(t *testing.T) {
	dir := initHome(t)
	oldID := seedEarlierAdmin(t, dir)
	newFakeInit(t, false)
	prev := removeSubscription
	calls := 0
	removeSubscription = func(d, id string) error {
		calls++
		if calls == 2 {
			return errors.New("disk on fire")
		}
		return prev(d, id)
	}
	t.Cleanup(func() { removeSubscription = prev })
	_, _, err := run(t, "parent", "admin", "init", "--force")
	want := "the new admin is written and the earlier admin's tokens no longer work, but cleaning up failed: disk on fire; 0 token records and 1 subscriptions remain; run the command again or remove them with envmgr parent token revoke / envmgr parent webhook remove"
	if err == nil || err.Error() != want {
		t.Fatalf("cleanup failure: %v", err)
	}
	c := loadCreds(t, dir)
	if c.AdminID == oldID {
		t.Fatal("the new admin was not written")
	}
	if n := subscriptionCount(t, dir); n != 1 {
		t.Fatalf("%d subscriptions, want 1 left", n)
	}
	// The token removal failing part-way is reported the same way.
	dir = initHome(t)
	seedEarlierAdmin(t, dir)
	newFakeInit(t, false)
	prevRevoke := revokeTokenRecord
	revokeTokenRecord = func(string, string) error { return errors.New("locked") }
	t.Cleanup(func() { revokeTokenRecord = prevRevoke })
	if _, _, err := run(t, "parent", "admin", "init", "--force"); err == nil || !strings.Contains(err.Error(), "cleaning up failed: locked; 2 token records and an unknown number of subscriptions remain") {
		t.Fatalf("token cleanup failure: %v", err)
	}
	if !admin.CredsPresent(dir) {
		t.Fatal("the new file is gone")
	}
}

func TestAdminInitForceKeepTokensAndWebhooks(t *testing.T) {
	dir := initHome(t)
	oldID := seedEarlierAdmin(t, dir)
	newFakeInit(t, false)
	_, stderr, err := run(t, "parent", "admin", "init", "--force", "--keep-tokens-and-webhooks")
	if err != nil {
		t.Fatalf("keep: %v (%s)", err, stderr)
	}
	if c := loadCreds(t, dir); c.AdminID != oldID {
		t.Fatalf("id %q, want the kept %q", c.AdminID, oldID)
	}
	recs, _ := admin.ListTokens(dir)
	if len(recs) != 2 || subscriptionCount(t, dir) != 2 {
		t.Fatalf("tokens %+v", recs)
	}
	if strings.Contains(stderr, "could not be read") || strings.Contains(stderr, "revoked") {
		t.Fatalf("output %q", stderr)
	}
}

// On a pre-G file, keep migrates first: the id-less token is bound to the
// id that is kept, so it keeps working.
func TestAdminInitKeepOnAPreGFile(t *testing.T) {
	dir := initHome(t)
	hash, _ := admin.HashPassword(initPassword)
	pre := map[string]any{"passwordHash": hash, "totpSecret": "JBSWY3DPEHPK3PXP", "recoveryCodes": []string{}, "createdAt": time.Now().UTC()}
	b, _ := json.Marshal(pre)
	if err := os.WriteFile(filepath.Join(dir, "admin-creds.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTokenRecord(t, dir, "old-ci", "")
	newFakeInit(t, false)
	if _, stderr, err := run(t, "parent", "admin", "init", "--force", "--keep-tokens-and-webhooks"); err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	c := loadCreds(t, dir)
	recs, _ := admin.ListTokens(dir)
	if c.AdminID == "" || len(recs) != 1 || recs[0].AdminID != c.AdminID {
		t.Fatalf("creds %+v tokens %+v", c, recs)
	}
}

// On an unreadable file, keep makes a new id, keeps the records unbound to
// it and says so.
func TestAdminInitKeepOnAnUnreadableFile(t *testing.T) {
	dir := initHome(t)
	oldID := seedEarlierAdmin(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "admin-creds.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	newFakeInit(t, false)
	_, stderr, err := run(t, "parent", "admin", "init", "--force", "--keep-tokens-and-webhooks")
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	if !strings.Contains(stderr, "admin-creds.json could not be read, so a new admin id was made; existing API tokens no longer work (their records are kept; revoke them or make new ones)") {
		t.Fatalf("output %q", stderr)
	}
	c := loadCreds(t, dir)
	recs, _ := admin.ListTokens(dir)
	if c.AdminID == "" || c.AdminID == oldID || len(recs) != 2 || subscriptionCount(t, dir) != 2 {
		t.Fatalf("creds %+v tokens %+v", c, recs)
	}
	for _, r := range recs {
		if r.AdminID == c.AdminID {
			t.Fatalf("a kept token was rebound: %+v", r)
		}
	}
}

func TestTokenCreateNeedsAnAdmin(t *testing.T) {
	dir := initHome(t)
	_, _, err := run(t, "parent", "token", "create", "--name", "ci", "--scope", "read", "--expires", "30d")
	if err == nil || err.Error() != "no admin exists yet; create the admin first (envmgr parent admin init, or the panel's setup page)" {
		t.Fatalf("no admin: %v", err)
	}
	if recs, _ := admin.ListTokens(dir); len(recs) != 0 {
		t.Fatal("a token was made without an admin")
	}
	// A pre-G file is migrated, then the token is made bound to it.
	hash, _ := admin.HashPassword(initPassword)
	b, _ := json.Marshal(map[string]any{"passwordHash": hash, "totpSecret": "JBSWY3DPEHPK3PXP", "recoveryCodes": []string{}})
	if err := os.WriteFile(filepath.Join(dir, "admin-creds.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := run(t, "parent", "token", "create", "--name", "ci", "--scope", "read", "--expires", "30d"); err != nil {
		t.Fatalf("create on a pre-G file: %v %s", err, stderr)
	}
	c := loadCreds(t, dir)
	recs, _ := admin.ListTokens(dir)
	if c.AdminID == "" || len(recs) != 1 || recs[0].AdminID != c.AdminID {
		t.Fatalf("creds %+v tokens %+v", c, recs)
	}
	// Any other failure has its own text.
	if err := os.WriteFile(filepath.Join(dir, "admin-creds.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = run(t, "parent", "token", "create", "--name", "ci2", "--scope", "read", "--expires", "30d")
	if err == nil || !strings.HasPrefix(err.Error(), "could not prepare admin-creds.json (") || !strings.HasSuffix(err.Error(), "); try again") {
		t.Fatalf("broken file: %v", err)
	}
}
