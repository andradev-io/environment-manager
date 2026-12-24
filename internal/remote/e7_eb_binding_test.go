package remote

// Gate E7, package eb: parent.json as a dotfiles job reads it. A read that
// meets a replace (on Windows the instant of the rename answers "does not
// exist" or "access denied") waits it out instead of reading "not bound",
// and a file that cannot be read is answered locked, never not_granted: a
// not_granted makes the parent drop its mirror of the allowance, and the
// next reconcile then drops the allowance itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// dotfilesAgent is an agent of h on w's machine with the dotfiles allowance
// recorded in its binding folder (returned).
func dotfilesAgent(t *testing.T, h *fakeHub, w dotWorld, caps ...string) (*Agent, string) {
	t.Helper()
	b := h.binding(caps...)
	dir := bound(t, b)
	writeAllowance(t, dir, CapDotfiles, time.Now())
	a, err := NewAgent(b, &profile.Store{Dir: w.envmgr}, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.BindingDir, a.HostsFile = &svc, false, dir, tempHosts(t)
	return a, dir
}

// midReplace leaves parent.json in dir missing with a temp file of
// writeFileAtomic holding its content next to it, as Windows shows a reader
// the instant of a rename, and renames it into place after a moment. It
// returns a function that waits for the rename.
func midReplace(t *testing.T, dir string) func() {
	t.Helper()
	path := filepath.Join(dir, bindingFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tmp := pendingReplace(t, path, raw)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	renamed := make(chan error, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		renamed <- os.Rename(tmp, path)
	}()
	return func() {
		t.Helper()
		if err := <-renamed; err != nil {
			t.Fatal(err)
		}
	}
}

// A dotfiles job that reads parent.json while it is being replaced waits for
// the new file: the allowance counts, the job runs.
func TestDotfilesAllowanceReadDuringReplace(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := dotfilesAgent(t, h, w)

	wait := midReplace(t, dir)
	ok, err := allowedNow(dir, a.b.Credential, CapDotfiles)
	wait()
	if !ok || err != nil {
		t.Fatalf("allowance read during a replace: %v %v", ok, err)
	}

	wait = midReplace(t, dir)
	res := ExecuteJobContext(context.Background(), a.target(), Job{Op: OpDotfilesStatus})
	wait()
	if !res.OK || res.Dotfiles == nil {
		t.Fatalf("status during a replace: %+v", res)
	}

	// A file that is really gone (a leave) is still not bound, at once.
	if err := os.Remove(filepath.Join(dir, bindingFile)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if res := ExecuteJobContext(context.Background(), a.target(), Job{Op: OpDotfilesStatus}); res.Code != CodeNotGranted || res.Dotfiles != nil {
		t.Fatalf("status with no binding: %+v", res)
	}
	if d := time.Since(start); d >= stateReadPause*stateReadTries {
		t.Fatalf("a missing parent.json took %v", d)
	}
}

// parent.json that cannot be read (a folder in its place, or text that is
// not JSON) answers locked, not not_granted, with no block and the fixed
// text; the job reaches nothing else.
func TestDotfilesAllowanceUnreadableAnswersLocked(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := dotfilesAgent(t, h, w)
	rb := recordBackend(t)
	path := filepath.Join(dir, bindingFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	run := func() Result {
		t.Helper()
		h.set(func(h *fakeHub) { h.jobs = append(h.jobs, `{"id":"%ID%","op":"dotfiles.status"}`) })
		if err := a.once(context.Background()); err != nil {
			t.Fatal(err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		var res Result
		if err := json.Unmarshal(h.results[len(h.results)-1], &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	for name, spoil := range map[string]func(){
		"a folder": func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"not JSON": func() {
			if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		spoil()
		rb.reset()
		res := run()
		if res.OK || res.Code != CodeLocked || res.Error != dotfilesTexts[CodeLocked] || res.Dotfiles != nil {
			t.Fatalf("%s: %+v", name, res)
		}
		if calls := rb.took(); len(calls) != 0 {
			t.Fatalf("%s: the job went on: %v", name, calls)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, good, 0o600); err != nil {
			t.Fatal(err)
		}
		if res := run(); !res.OK {
			t.Fatalf("%s, repaired: %+v", name, res)
		}
	}
}

// A job answered locked because parent.json cannot be read leaves one line
// in this machine's agent log that names the file and says why (the fixed
// text of locked speaks of another dotfiles change, and the job line only of
// code=locked), so the person at the machine is not left retrying. The line
// never holds a value of the file (its credential above all), and nothing of
// it reaches the parent.
func TestUnreadableAllowanceLogged(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := dotfilesAgent(t, h, w)
	path := filepath.Join(dir, bindingFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(good, &m); err != nil {
		t.Fatal(err)
	}
	const marker = "4242424242" // stands for a value of the file
	with := func(field, value string) []byte {
		c := map[string]json.RawMessage{field: json.RawMessage(value)}
		for k, v := range m {
			if k != field {
				c[k] = v
			}
		}
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, tc := range []struct {
		name    string
		content []byte // nil: a folder in its place
		want    string
	}{
		{"a folder", nil, bindingFile},
		{"not JSON", []byte("{not json"), "parent.json is not valid JSON"},
		{"a credential of the wrong type", with("credential", marker), "a field of parent.json has the wrong type (credential)"},
		{"a time that cannot be read", with("enrolledAt", `"`+marker+`"`), "a time in parent.json cannot be read"},
	} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if tc.content == nil {
			err = os.Mkdir(path, 0o700)
		} else {
			err = os.WriteFile(path, tc.content, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		buf := &syncBuf{}
		a.log = log.New(buf, "", 0)
		h.set(func(h *fakeHub) { h.jobs = append(h.jobs, `{"id":"%ID%","op":"dotfiles.status"}`) })
		if err := a.once(context.Background()); err != nil {
			t.Fatal(err)
		}
		h.mu.Lock()
		answer := string(h.results[len(h.results)-1])
		h.mu.Unlock()
		// first the values, without printing what holds them; every later
		// message prints with them hidden
		logged := buf.String()
		for what, s := range map[string]string{"the agent log": logged, "the answer": answer} {
			if strings.Contains(s, marker) || strings.Contains(s, a.b.Credential) {
				t.Fatalf("%s: %s holds a value of parent.json", tc.name, what)
			}
		}
		hide := strings.NewReplacer(marker, "<value>", a.b.Credential, "<credential>")
		var res Result
		if err := json.Unmarshal([]byte(answer), &res); err != nil {
			t.Fatal(err)
		}
		if res.OK || res.Code != CodeLocked || res.Error != dotfilesTexts[CodeLocked] || res.Dotfiles != nil {
			t.Fatalf("%s: the answer is more than the fixed refusal: %s", tc.name, hide.Replace(answer))
		}
		lines := strings.Split(strings.TrimSpace(hide.Replace(logged)), "\n")
		var why []string
		for _, l := range lines {
			if strings.Contains(l, "could not be read") {
				why = append(why, l)
			}
		}
		if len(why) != 1 || !strings.Contains(why[0], "answered locked") || !strings.Contains(why[0], tc.want) {
			t.Fatalf("%s: agent log %q", tc.name, lines)
		}
		if !strings.Contains(logged, "code=locked") {
			t.Fatalf("%s: no job line: %q", tc.name, lines)
		}
	}
	// LoadBinding's own error (agent status, allow and deny show it) names
	// the field as Binding's, not as the decoding wrapper's.
	if err := os.WriteFile(path, with("credential", marker), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadBinding(dir)
	switch {
	case err == nil:
		t.Fatal("LoadBinding read a credential of the wrong type")
	case strings.Contains(err.Error(), marker):
		t.Fatal("LoadBinding's error holds the value of the field")
	case !strings.Contains(err.Error(), "Binding.credential") || strings.Contains(err.Error(), "plain"):
		t.Fatalf("LoadBinding: %v", err)
	}
}

// allowedEntries are the entries of "allowed" in dir's parent.json, each
// compacted.
func allowedEntries(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, bindingFile))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Allowed []json.RawMessage `json:"allowed"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(f.Allowed))
	for _, e := range f.Allowed {
		var b bytes.Buffer
		if err := json.Compact(&b, e); err != nil {
			t.Fatal(err)
		}
		out = append(out, b.String())
	}
	return out
}

// Allowances a newer envmgr recorded for capabilities this one does not
// know, with every field they carry, survive each rewrite of parent.json by
// this envmgr (allow, deny, the reconcile); they are never evaluated. Of this
// envmgr's own capability only the first entry counts, and a later one never
// comes back once the first is denied.
func TestRewriteKeepsUnknownAllowances(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	path := filepath.Join(dir, bindingFile)
	const newer = `{"cap":"printers","since":"2026-12-01T10:00:00Z","scope":["apt","brew"],"by":"a newer envmgr"}`
	const hubCap = `{"cap":"hosts","since":"2026-12-01T10:00:00Z"}`
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readTestFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	m["allowed"] = json.RawMessage(`[` + newer + `,{"cap":"dotfiles","since":"2026-12-01T10:00:00Z"},` + hubCap + `,{"cap":"dotfiles","since":"2026-12-02T10:00:00Z"}]`)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got := loadBound(t, dir)
	if !got.Allows(CapDotfiles) || got.Allows("printers") || got.Allows(CapHosts) || len(got.Allowed) != 1 || got.Allowed[0].Since.Day() != 1 {
		t.Fatalf("allowances: %+v", got.Allowed)
	}
	kept := func(stage string, dotfilesEntries int) {
		t.Helper()
		var others []string
		n := 0
		for _, e := range allowedEntries(t, dir) {
			if strings.Contains(e, `"cap":"dotfiles"`) {
				n++
				continue
			}
			others = append(others, e)
		}
		if len(others) != 2 || others[0] != newer || others[1] != hubCap || n != dotfilesEntries {
			t.Fatalf("%s: allowed %v", stage, allowedEntries(t, dir))
		}
	}

	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	kept("allow", 1)
	if res, err := DenyLocalCap(context.Background(), dir, CapDotfiles); err != nil || !res.Removed {
		t.Fatalf("deny: %+v %v", res, err)
	}
	kept("deny", 0)
	if loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("a later dotfiles entry came back after the deny")
	}
	writeAllowance(t, dir, CapDotfiles, time.Now().Add(-time.Hour))
	kept("allow again", 1)
	a, _ := reconcileAgent(t, b, dir)
	a.reconcileAllowances(time.Now(), AgentInfo{})
	kept("reconcile", 0)

	// Only the first dotfiles entry ever counts: one that cannot be read is
	// no allowance, and the readable one after it does not stand in for it.
	if err := json.Unmarshal([]byte(readTestFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	m["allowed"] = json.RawMessage(`[{"cap":"dotfiles","since":"not a time"},{"cap":"dotfiles","since":"2026-12-02T10:00:00Z"},` + newer + `]`)
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadBound(t, dir); got.Allows(CapDotfiles) || len(got.Allowed) != 0 {
		t.Fatalf("an unreadable first entry: %+v", got.Allowed)
	}

	// A join --force starts a new binding: nothing of the old one stays.
	if err := SaveBinding(dir, h.binding()); err != nil {
		t.Fatal(err)
	}
	if e := allowedEntries(t, dir); len(e) != 0 {
		t.Fatalf("a new binding: %v", e)
	}
}

// olderBinding is parent.json as an envmgr older than phase E reads it (its
// Binding had no Allowed).
type olderBinding struct {
	Parent      string    `json:"parent"`
	Addr        string    `json:"addr"`
	Fingerprint string    `json:"fingerprint"`
	Credential  string    `json:"credential"`
	Name        string    `json:"name"`
	Role        Role      `json:"role"`
	Caps        []string  `json:"caps,omitempty"`
	EnrolledAt  time.Time `json:"enrolledAt"`
}

// A parent.json this envmgr wrote, allowances and kept entries included,
// still loads in an older envmgr (an envmgr downgraded on the machine): it
// decodes with the older struct and passes the older LoadBinding's checks.
func TestOlderEnvmgrReadsBinding(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding(CapHosts)
	dir := bound(t, b)
	path := filepath.Join(dir, bindingFile)
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readTestFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	m["allowed"] = json.RawMessage(`[{"cap":"printers","since":"2026-12-01T10:00:00Z","scope":["apt"]}]`)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	written := readTestFile(t, path)
	if !strings.Contains(written, `"cap": "dotfiles"`) || !strings.Contains(written, `"cap": "printers"`) {
		t.Fatalf("parent.json: %s", written)
	}
	var old olderBinding
	if err := json.Unmarshal([]byte(written), &old); err != nil {
		t.Fatalf("an older envmgr cannot decode parent.json: %v", err)
	}
	fp, err := NormalizeFingerprint(old.Fingerprint)
	if err != nil || ValidAddress(old.Addr) != nil || !validSecret(old.Credential) || !old.Role.Valid() || !ValidCaps(old.Caps) {
		t.Fatalf("an older envmgr refuses parent.json: %v", err)
	}
	want, _ := NormalizeFingerprint(b.Fingerprint)
	if old.Parent != b.Parent || old.Addr != b.Addr || fp != want || old.Credential != b.Credential || old.Name != b.Name ||
		old.Role != b.Role || !reflect.DeepEqual(old.Caps, b.Caps) || !old.EnrolledAt.Equal(b.EnrolledAt) {
		t.Fatal("an older envmgr reads another binding")
	}
}

// An allowance dated further ahead than clocks drift apart (a clock set
// back after the allow, or a hand-edited parent.json) cannot be "after the
// ping began" for real: when the parent lacks the cap the reconcile drops it
// as one from before the ping. One a little ahead stays (an allow whose 204
// came after the ping began).
func TestReconcileDropsFutureAllowance(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	a, _ := reconcileAgent(t, b, dir)
	start := time.Now()
	writeAllowance(t, dir, CapDotfiles, start.Add(time.Minute))
	a.reconcileAllowances(start, AgentInfo{})
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("an allowance a minute after the ping began was dropped")
	}
	for _, ahead := range []time.Duration{sinceSkew + time.Minute, 24 * time.Hour, 50 * 365 * 24 * time.Hour} {
		writeAllowance(t, dir, CapDotfiles, time.Now().Add(ahead))
		a.reconcileAllowances(time.Now(), AgentInfo{Caps: []string{CapDotfiles}})
		if !loadBound(t, dir).Allows(CapDotfiles) {
			t.Fatalf("%v ahead: dropped although the parent lists it", ahead)
		}
		a.reconcileAllowances(time.Now(), AgentInfo{})
		if loadBound(t, dir).Allows(CapDotfiles) {
			t.Fatalf("%v ahead: kept although the parent no longer lists it", ahead)
		}
	}
}

// The parent's own error text in an announce's error (allow and deny show
// it to the person) is escaped and capped: no control character reaches the
// terminal and a parent cannot fill it with megabytes.
func TestAnnounceErrorTextEscapedAndCapped(t *testing.T) {
	h := newFakeHub(t)
	const hostile = "boom\x1b[2J\r\nfake: error\U0000202e"
	const escaped = `boom\x1b[2J\x0d\x0afake: error` + `\` + "u202e" // as dotfiles.Printable shows it
	for _, tc := range []struct {
		text, want string
		cut        bool
	}{
		{hostile, escaped, false},
		{hostile + strings.Repeat("x", 1<<20), escaped, true},
		{strings.Repeat("\x07", 200), `\x07\x07`, true},
		{strings.Repeat("é", 200), "éé", true},
	} {
		h.set(func(h *fakeHub) { h.capsStatus, h.capsError = http.StatusInternalServerError, tc.text })
		b := h.binding()
		dir := bound(t, b)
		_, allowErr := AllowLocalCap(context.Background(), dir, b, CapDotfiles)
		writeAllowance(t, dir, CapDotfiles, time.Now())
		res, err := DenyLocalCap(context.Background(), dir, CapDotfiles)
		if err != nil || !res.Removed {
			t.Fatalf("deny: %+v %v", res, err)
		}
		for what, e := range map[string]error{"allow": allowErr, "deny": res.Notified} {
			var ae *APIError
			if !errors.As(e, &ae) || StatusOf(e) != http.StatusInternalServerError {
				t.Fatalf("%s: %v", what, e)
			}
			msg := ae.Message
			if len(msg) > maxHubTextBytes || !strings.HasPrefix(msg, tc.want) || dotfiles.Printable(msg) != msg {
				t.Fatalf("%s: %d bytes %q", what, len(msg), msg)
			}
			if !utf8.ValidString(msg) || strings.HasSuffix(msg, "...") != tc.cut {
				t.Fatalf("%s: %q", what, msg)
			}
			if !strings.HasSuffix(e.Error(), " (HTTP 500)") {
				t.Fatalf("%s: %q", what, e.Error())
			}
		}
	}
}

// End to end over a real parent: a dotfiles job that cannot read parent.json
// is answered locked, the parent keeps its mirror of the allowance, and once
// the file reads again the next job runs.
func TestUnreadableBindingKeepsParentMirror(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	if _, err := AllowLocalCap(context.Background(), c.dir, c.binding, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.BindingDir, a.MaxBackoff, a.HostsFile = &svc, false, c.dir, 200*time.Millisecond, tempHosts(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, func() bool {
		st, _ := e.admin.Agents()
		for _, s := range st {
			if s.Name == "kid" && s.Online {
				return true
			}
		}
		return false
	})
	relay := func() Result {
		t.Helper()
		res, err := e.rh.Hub.Relay(context.Background(), "kid", Job{Op: OpDotfilesStatus})
		if err != nil {
			t.Fatalf("relay: %v", err)
		}
		return res
	}
	if res := relay(); !res.OK {
		t.Fatalf("status: %+v", res)
	}
	path := filepath.Join(c.dir, bindingFile)
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if res := relay(); res.OK || res.Code != CodeLocked {
		t.Fatalf("status with parent.json unreadable: %+v", res)
	}
	if rec, err := e.st.Agent("kid"); err != nil || !HasCap(rec.Caps, CapDotfiles) {
		t.Fatalf("the parent dropped its mirror: %+v %v", rec.Caps, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".moved", path); err != nil {
		t.Fatal(err)
	}
	if res := relay(); !res.OK {
		t.Fatalf("status after the repair: %+v", res)
	}
}
