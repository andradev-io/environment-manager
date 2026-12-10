package agent

// Admin panel phase E, section 2 of the design note and section 11 group 4:
// `envmgr agent allow|deny <cap>`, the allowances in `agent status`, `agent
// leave`, and the parent's texts escaped in every one of them. The parent
// is a fake over pinned TLS (httptest), the terminal and the answer are
// injected, the agent folder is a temp folder: no real hub, terminal, home
// or ENVMGR_HOME.

import (
	"bytes"
	gocontext "context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/prompt"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// announce is one POST /v1/agent/caps the fake parent took, with its bearer
// and the time just before it answered.
type announce struct {
	Cap        string `json:"cap"`
	Allowed    bool   `json:"allowed"`
	auth       string
	answeredAt time.Time
}

// fakeParent answers ping, the local-cap announce and leave. A status of 0
// is the normal answer (200 for ping, 204 for the others); errText is the
// JSON error text of any other answer.
type fakeParent struct {
	srv *httptest.Server

	mu         sync.Mutex
	capsStatus int
	pingStatus int
	pingCaps   []string
	errText    string
	announces  []announce
	pings      int
	leaves     int
}

func newFakeParent(t *testing.T) *fakeParent {
	t.Helper()
	p := &fakeParent{}
	fail := func(w http.ResponseWriter, status int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": p.errText})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agent/caps", func(w http.ResponseWriter, r *http.Request) {
		var a announce
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		a.auth = r.Header.Get("Authorization")
		a.answeredAt = time.Now()
		p.announces = append(p.announces, a)
		if p.capsStatus != 0 {
			fail(w, p.capsStatus)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/agent/ping", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.pings++
		if p.pingStatus != 0 {
			fail(w, p.pingStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(remote.AgentInfo{Name: "kid", Role: remote.RoleReadWrite, Caps: p.pingCaps, Parent: "fake"})
	})
	mux.HandleFunc("POST /v1/agent/leave", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.leaves++
		if p.capsStatus != 0 {
			fail(w, p.capsStatus)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// A certificate of its own: every httptest TLS server shares one built-in
	// certificate, so a test that closes its parent ("offline") could reach
	// another test's fake parent on a reused port and pass the pin. With its
	// own certificate a reused port fails the pin like an offline parent.
	id, err := remote.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p.srv = httptest.NewUnstartedServer(mux)
	p.srv.TLS = &tls.Config{Certificates: []tls.Certificate{id.Cert}}
	p.srv.StartTLS()
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeParent) set(f func(p *fakeParent)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakeParent) announced() []announce {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]announce(nil), p.announces...)
}

func (p *fakeParent) left() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.leaves
}

// binding is a binding to this parent with a fresh credential.
func (p *fakeParent) binding(label string) *remote.Binding {
	cred := make([]byte, remote.SecretBytes)
	if _, err := rand.Read(cred); err != nil {
		panic(err)
	}
	return &remote.Binding{
		Parent:      label,
		Addr:        p.srv.Listener.Addr().String(),
		Fingerprint: remote.Fingerprint(p.srv.Certificate().Raw),
		Credential:  hex.EncodeToString(cred),
		Name:        "kid",
		Role:        remote.RoleReadWrite,
		EnrolledAt:  time.Now().UTC(),
	}
}

// bound saves b in a new agent folder and returns the folder.
func bound(t *testing.T, b *remote.Binding) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent")
	if err := remote.SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	return dir
}

// withAllowance saves b with a dotfiles allowance since the given time.
func withAllowance(t *testing.T, b *remote.Binding, since time.Time) string {
	t.Helper()
	b.Allowed = []remote.LocalAllowance{{Cap: remote.CapDotfiles, Since: since.UTC()}}
	return bound(t, b)
}

func bindingBytes(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "parent.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func loadBound(t *testing.T, dir string) *remote.Binding {
	t.Helper()
	b, err := remote.LoadBinding(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeTTY is the injected terminal: whether stdin and stderr are terminals,
// the answer, and what was done in which order.
type fakeTTY struct {
	terminal   bool
	answer     bool
	confirmErr error
	discardErr error

	mu    sync.Mutex
	steps []string // "terminal", "discard", "confirm"
	asked []string
}

func (f *fakeTTY) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, s)
}

func (f *fakeTTY) did() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.steps...)
}

func (f *fakeTTY) deps(dir string) deps {
	return deps{
		agentDir: func() (string, error) { return dir, nil },
		terminal: func() bool { f.record("terminal"); return f.terminal },
		discard: func(io.Writer) error {
			f.record("discard")
			return f.discardErr
		},
		confirm: func(_ gocontext.Context, _ io.Writer, q string) (bool, error) {
			f.record("confirm")
			f.mu.Lock()
			f.asked = append(f.asked, q)
			f.mu.Unlock()
			return f.answer, f.confirmErr
		},
	}
}

// run executes args against a fresh root built with d and returns stdout,
// stderr and the error.
func run(t *testing.T, d deps, args ...string) (string, string, error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	newCommand(&context.EnvContext{}, root, d)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

// Without a terminal on stdin and stderr, allow refuses before anything:
// no binding read, no question, nothing sent to the parent, nothing written.
func TestAllowNeedsATerminal(t *testing.T) {
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	before := bindingBytes(t, dir)
	tty := &fakeTTY{terminal: false, answer: true}
	out, errOut, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles")
	if err == nil || !strings.Contains(err.Error(), "run this yourself on this machine") {
		t.Fatalf("allow without a terminal: %v", err)
	}
	if got := tty.did(); len(got) != 1 || got[0] != "terminal" {
		t.Fatalf("allow without a terminal went on to %v", got)
	}
	if n := len(p.announced()); n != 0 {
		t.Fatalf("allow without a terminal told the parent %d times", n)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("allow without a terminal wrote parent.json")
	}
	if out != "" || strings.Contains(errOut, "If you allow") {
		t.Fatalf("stdout %q, stderr %q", out, errOut)
	}
	// Without a terminal check or a way to ask, it refuses too (fail closed).
	_, _, err = run(t, deps{agentDir: func() (string, error) { return dir, nil }}, "agent", "allow", "dotfiles")
	if err == nil || !strings.Contains(err.Error(), "run this yourself on this machine") {
		t.Fatalf("allow without deps: %v", err)
	}
	if n := len(p.announced()); n != 0 || !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatalf("allow without deps told the parent %d times or wrote parent.json", n)
	}
}

// There is no --yes: the flag is unknown and nothing is sent.
func TestAllowHasNoYes(t *testing.T) {
	root := &cobra.Command{Use: "envmgr"}
	newCommand(&context.EnvContext{}, root, deps{})
	cmd, _, err := root.Find([]string{"agent", "allow"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"yes", "force", "assume-yes"} {
		if cmd.Flags().Lookup(name) != nil {
			t.Errorf("agent allow has a --%s flag", name)
		}
	}
	for _, short := range []string{"y", "f"} {
		if cmd.Flags().ShorthandLookup(short) != nil {
			t.Errorf("agent allow has a -%s flag", short)
		}
	}
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	tty := &fakeTTY{terminal: true, answer: true}
	if _, _, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles", "--yes"); err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("allow --yes: %v", err)
	}
	if len(tty.did()) != 0 || len(p.announced()) != 0 {
		t.Fatalf("allow --yes went on: %v, %d announces", tty.did(), len(p.announced()))
	}
}

// A declined question, input that ends, a quit, and typed-ahead input that
// could not be discarded all leave the parent untold and the file unchanged.
func TestAllowDeclinedSendsAndWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		tty        func() *fakeTTY
		wantErr    string
		wantAsked  bool
		wantStderr string
	}{
		{name: "no", tty: func() *fakeTTY { return &fakeTTY{terminal: true, answer: false} }, wantAsked: true, wantStderr: "Not allowed; nothing was sent or changed."},
		{name: "end of input", tty: func() *fakeTTY { return &fakeTTY{terminal: true, answer: true, confirmErr: prompt.ErrEndOfInput} }, wantAsked: true, wantStderr: "Not allowed"},
		{name: "quit", tty: func() *fakeTTY { return &fakeTTY{terminal: true, answer: true, confirmErr: prompt.ErrQuit} }, wantAsked: true, wantStderr: "Not allowed"},
		{name: "other read error", tty: func() *fakeTTY { return &fakeTTY{terminal: true, answer: true, confirmErr: errors.New("read failed")} }, wantAsked: true, wantErr: "nothing was sent or changed"},
		{name: "stale input", tty: func() *fakeTTY { return &fakeTTY{terminal: true, answer: true, discardErr: prompt.ErrStaleInput} }, wantErr: "the question was not asked and nothing was sent or changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeParent(t)
			dir := bound(t, p.binding("hub"))
			before := bindingBytes(t, dir)
			tty := tc.tty()
			out, errOut, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles")
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("allow: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("allow: %v, want %q", err, tc.wantErr)
			}
			steps := strings.Join(tty.did(), ",")
			want := "terminal,discard"
			if tc.wantAsked {
				want += ",confirm"
			}
			if steps != want {
				t.Fatalf("steps %s, want %s (typed-ahead input is discarded right before the question)", steps, want)
			}
			if n := len(p.announced()); n != 0 {
				t.Fatalf("the parent was told %d times", n)
			}
			if !bytes.Equal(before, bindingBytes(t, dir)) {
				t.Fatal("parent.json was written")
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			if !strings.Contains(errOut, tc.wantStderr) {
				t.Fatalf("stderr %q, want %q", errOut, tc.wantStderr)
			}
			// The disclosure came first, on stderr.
			if !strings.Contains(errOut, "If you allow dotfiles control") {
				t.Fatalf("no disclosure on stderr: %q", errOut)
			}
		})
	}
}

// The disclosure says what the parent may then do, what it never can, and
// how to undo it; the question defaults to no and names the parent.
func TestAllowDisclosure(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub-one")
	b.Role = remote.RoleReadOnly
	dir := bound(t, b)
	tty := &fakeTTY{terminal: true, answer: false}
	_, errOut, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Parent "hub-one"`, "with role ro",
		"repository's state", "names of its entries",
		"pull it", "in link mode every linked file", "show a link plan", "link it", "backup", "TOTP", "unlink it",
		"never clone or register a repository", "path", "URL", "run a command",
		"read-only role", "root, elevated or as a", "envmgr agent deny dotfiles", "panel",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("disclosure lacks %q:\n%s", want, errOut)
		}
	}
	if len(tty.asked) != 1 || !strings.Contains(tty.asked[0], `"hub-one"`) {
		t.Fatalf("question %q", tty.asked)
	}
}

// The yes path: the parent is told first (allowed:true, with this binding's
// credential), and the allowance is recorded only after its 204, with
// Since after the answer. Nothing goes to stdout.
func TestAllowRecordsAfterTheParentsYes(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	dir := bound(t, b)
	tty := &fakeTTY{terminal: true, answer: true}
	out, errOut, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles")
	if err != nil {
		t.Fatalf("allow: %v (%s)", err, errOut)
	}
	got := p.announced()
	if len(got) != 1 || got[0].Cap != remote.CapDotfiles || !got[0].Allowed || got[0].auth != "Bearer "+b.Credential {
		t.Fatalf("announces %+v", got)
	}
	al, ok := loadBound(t, dir).Allowance(remote.CapDotfiles)
	if !ok {
		t.Fatal("no allowance recorded after the parent's 204")
	}
	if al.Since.Before(got[0].answeredAt) {
		t.Fatalf("since %v is before the parent answered (%v)", al.Since, got[0].answeredAt)
	}
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	if !strings.Contains(errOut, "Allowed: parent \"hub\"") || !strings.Contains(errOut, "envmgr agent deny dotfiles") {
		t.Fatalf("stderr %q", errOut)
	}

	// Allowing again re-announces and moves Since forward.
	tty2 := &fakeTTY{terminal: true, answer: true}
	_, errOut, err = run(t, tty2.deps(dir), "agent", "allow", "dotfiles")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "already allowed") || len(p.announced()) != 2 {
		t.Fatalf("second allow: %q, %d announces", errOut, len(p.announced()))
	}
	again, _ := loadBound(t, dir).Allowance(remote.CapDotfiles)
	if again.Since.Before(al.Since) {
		t.Fatalf("since went back: %v < %v", again.Since, al.Since)
	}
}

// Any answer but a 204, and an unreachable parent, leave parent.json as it
// was: 404 is an older parent, 401 a revoked machine.
func TestAllowWritesNothingWithoutThe204(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		down    bool
		is      error
		wantErr string
	}{
		{name: "older parent", status: http.StatusNotFound, is: remote.ErrParentTooOld},
		{name: "revoked", status: http.StatusUnauthorized, is: remote.ErrRevoked},
		// the parent's budget of allowance changes, not a failed login
		{name: "too many changes", status: http.StatusTooManyRequests, is: remote.ErrTooManyAllowanceChanges, wantErr: "the parent refused: too many allowance changes; try again in a minute"},
		{name: "refused", status: http.StatusBadRequest, wantErr: "the allowance was not recorded on this machine"},
		{name: "server error", status: http.StatusInternalServerError, wantErr: "the allowance was not recorded on this machine"},
		{name: "unreachable", down: true, wantErr: "the allowance was not recorded on this machine"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeParent(t)
			p.set(func(p *fakeParent) { p.capsStatus, p.errText = tc.status, "no" })
			dir := bound(t, p.binding("hub"))
			before := bindingBytes(t, dir)
			if tc.down {
				p.srv.Close()
			}
			tty := &fakeTTY{terminal: true, answer: true}
			out, _, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles")
			switch {
			case err == nil:
				t.Fatal("allow succeeded")
			case tc.is != nil && !errors.Is(err, tc.is):
				t.Fatalf("allow: %v, want %v", err, tc.is)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Fatalf("allow: %v, want %q", err, tc.wantErr)
			case strings.Contains(err.Error(), "failed attempts"):
				t.Fatalf("allow: %v, the text of a failed login", err)
			}
			if !bytes.Equal(before, bindingBytes(t, dir)) {
				t.Fatal("parent.json was written")
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
		})
	}
}

// Only the child-local capabilities can be allowed or denied; hosts and
// inventory come with an invite. The argument is checked before anything.
func TestAllowDenyOnlyLocalCaps(t *testing.T) {
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	before := bindingBytes(t, dir)
	for _, c := range []string{"hosts", "inventory", "printers", "Packages", "Dotfiles", "", "dot\x1b[2Jfiles"} {
		for _, verb := range []string{"allow", "deny"} {
			tty := &fakeTTY{terminal: true, answer: true}
			_, _, err := run(t, tty.deps(dir), "agent", verb, c)
			if err == nil || !strings.Contains(err.Error(), "unknown capability") {
				t.Fatalf("%s %q: %v", verb, c, err)
			}
			if strings.ContainsRune(err.Error(), 0x1b) {
				t.Fatalf("%s: the argument was printed unescaped: %q", verb, err.Error())
			}
			if len(tty.did()) != 0 {
				t.Fatalf("%s %q went on to %v", verb, c, tty.did())
			}
		}
	}
	if n := len(p.announced()); n != 0 {
		t.Fatalf("the parent was told %d times", n)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("parent.json was written")
	}
}

// Without a binding, allow and deny say so and send nothing.
func TestAllowDenyNotBound(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agent")
	for _, verb := range []string{"allow", "deny"} {
		tty := &fakeTTY{terminal: true, answer: true}
		if _, _, err := run(t, tty.deps(dir), "agent", verb, "dotfiles"); !errors.Is(err, remote.ErrNotBound) {
			t.Fatalf("%s without a binding: %v", verb, err)
		}
		if strings.Contains(strings.Join(tty.did(), ","), "confirm") {
			t.Fatalf("%s without a binding asked", verb)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the agent folder was made: %v", err)
	}
}

// deny removes the allowance here first, asks nothing, then tells the
// parent (allowed:false). The removal stands when the parent is down,
// refuses or is older; a 401 is ErrRevoked after the removal.
func TestDenyRemovesLocallyFirst(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		down       bool
		is         error
		wantStderr string
	}{
		{name: "told", wantStderr: "The parent was told."},
		{name: "parent down", down: true, wantStderr: "Could not tell the parent"},
		{name: "server error", status: http.StatusInternalServerError, wantStderr: "Could not tell the parent"},
		{name: "older parent", status: http.StatusNotFound, wantStderr: "older envmgr"},
		{name: "too many changes", status: http.StatusTooManyRequests, wantStderr: "Could not tell the parent (the parent refused: too many allowance changes; try again in a minute)"},
		{name: "revoked", status: http.StatusUnauthorized, is: remote.ErrRevoked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeParent(t)
			p.set(func(p *fakeParent) { p.capsStatus = tc.status })
			b := p.binding("hub")
			dir := withAllowance(t, b, time.Now().Add(-time.Hour))
			if tc.down {
				p.srv.Close()
			}
			tty := &fakeTTY{terminal: false} // no terminal needed
			out, errOut, err := run(t, tty.deps(dir), "agent", "deny", "dotfiles")
			if tc.is != nil {
				if !errors.Is(err, tc.is) {
					t.Fatalf("deny: %v, want %v", err, tc.is)
				}
			} else if err != nil {
				t.Fatalf("deny: %v", err)
			}
			if loadBound(t, dir).Allows(remote.CapDotfiles) {
				t.Fatal("the local allowance is still there")
			}
			if len(tty.did()) != 0 {
				t.Fatalf("deny used the terminal: %v", tty.did())
			}
			if !tc.down {
				got := p.announced()
				if len(got) != 1 || got[0].Cap != remote.CapDotfiles || got[0].Allowed {
					t.Fatalf("announces %+v", got)
				}
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			if !strings.Contains(errOut, "the local dotfiles allowance was removed") || !strings.Contains(errOut, tc.wantStderr) {
				t.Fatalf("stderr %q, want %q", errOut, tc.wantStderr)
			}
		})
	}

	// Nothing allowed: nothing removed, the parent is still told (a stale
	// copy there is corrected).
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	_, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "dotfiles")
	if err != nil || !strings.Contains(errOut, "was not allowed on this machine") {
		t.Fatalf("deny without an allowance: %v %q", err, errOut)
	}
	if got := p.announced(); len(got) != 1 || got[0].Allowed {
		t.Fatalf("announces %+v", got)
	}
}

// holdBindingLock takes the binding lock of dir as another envmgr would.
func holdBindingLock(t *testing.T, dir string) {
	t.Helper()
	unlock, err := filelock.TryLock(filepath.Join(dir, "parent.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
}

// A held binding lock makes allow fail after its 2-s wait with nothing
// written (the announce, which runs without the lock, was already sent).
func TestAllowBindingLockBusy(t *testing.T) {
	t.Parallel()
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	before := bindingBytes(t, dir)
	holdBindingLock(t, dir)
	start := time.Now()
	_, _, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "dotfiles")
	if !errors.Is(err, remote.ErrBindingBusy) || !strings.Contains(err.Error(), "another envmgr is changing this machine's parent binding; try again") {
		t.Fatalf("allow with the lock held: %v", err)
	}
	if waited := time.Since(start); waited < 1500*time.Millisecond {
		t.Fatalf("allow gave up after %v, before its wait", waited)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("allow wrote parent.json with the lock held")
	}
}

// A held binding lock makes deny fail after its 2-s wait: the allowance
// stays and the parent is not told.
func TestDenyBindingLockBusy(t *testing.T) {
	t.Parallel()
	p := newFakeParent(t)
	dir := withAllowance(t, p.binding("hub"), time.Now().Add(-time.Hour))
	before := bindingBytes(t, dir)
	holdBindingLock(t, dir)
	start := time.Now()
	_, _, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "dotfiles")
	if !errors.Is(err, remote.ErrBindingBusy) {
		t.Fatalf("deny with the lock held: %v", err)
	}
	if waited := time.Since(start); waited < 1500*time.Millisecond {
		t.Fatalf("deny gave up after %v, before its wait", waited)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("deny wrote parent.json with the lock held")
	}
	if n := len(p.announced()); n != 0 {
		t.Fatalf("deny told the parent %d times without removing anything", n)
	}
}

// A held binding lock makes leave fail after its 10-s wait; the parent was
// told and leave says so (its own text, not RemoveBinding's, which cannot
// know), parent.json stays.
func TestLeaveBindingLockBusy(t *testing.T) {
	t.Parallel()
	p := newFakeParent(t)
	dir := withAllowance(t, p.binding("hub"), time.Now().Add(-time.Hour))
	before := bindingBytes(t, dir)
	holdBindingLock(t, dir)
	start := time.Now()
	out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "leave")
	if !errors.Is(err, remote.ErrBindingBusy) || !strings.Contains(err.Error(), "the parent was told") || !strings.Contains(err.Error(), "run `envmgr agent leave` again") {
		t.Fatalf("leave with the lock held: %v", err)
	}
	if strings.Contains(errOut+err.Error(), "not told") || strings.Contains(errOut, "could not notify") {
		t.Fatalf("leave with the parent told said:\n%s\n%v", errOut, err)
	}
	if waited := time.Since(start); waited < 8*time.Second {
		t.Fatalf("leave gave up after %v, before its wait", waited)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("leave changed parent.json with the lock held")
	}
	if p.left() != 1 {
		t.Fatalf("the parent was told %d times", p.left())
	}
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
}

// leave tells the parent and removes parent.json, and the local allowances
// with it; a new binding starts without them.
func TestLeaveDropsAllowances(t *testing.T) {
	p := newFakeParent(t)
	dir := withAllowance(t, p.binding("hub"), time.Now().Add(-time.Hour))
	out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "leave")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "parent.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("parent.json is still there: %v", err)
	}
	if _, err := remote.LoadBinding(dir); !errors.Is(err, remote.ErrNotBound) {
		t.Fatalf("binding after leave: %v", err)
	}
	if p.left() != 1 {
		t.Fatalf("the parent was told %d times", p.left())
	}
	if out != "" || !strings.Contains(errOut, `left parent "hub"`) || !strings.Contains(errOut, "the local allowances (dotfiles) went with the binding") {
		t.Fatalf("stdout %q, stderr %q", out, errOut)
	}
	// deny and status now say "not bound".
	if _, _, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "dotfiles"); !errors.Is(err, remote.ErrNotBound) {
		t.Fatalf("deny after leave: %v", err)
	}
}

// status lists the allowances with their since; entries for a capability
// this envmgr does not know are not listed; a binding written before phase
// E loads and lists none; a parent that no longer lists an allowance gets a
// note.
func TestStatusListsAllowances(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	since := time.Date(2026, 12, 9, 10, 27, 0, 0, time.UTC)
	dir := withAllowance(t, b, since)
	// Add an allowance a newer envmgr might write; this one ignores it.
	raw := bindingBytes(t, dir)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["allowed"] = append(m["allowed"].([]any), map[string]any{"cap": "printers", "since": since.Format(time.RFC3339)})
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "parent.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	p.set(func(p *fakeParent) { p.pingCaps = []string{remote.CapDotfiles} })
	out, _, err := run(t, (&fakeTTY{}).deps(dir), "agent", "status")
	if err != nil {
		t.Fatal(err)
	}
	wantLine := "allowed:     dotfiles (since " + since.Local().Format("2006-01-02 15:04") + ")"
	if !strings.Contains(out, wantLine) || strings.Contains(out, "printers") || !strings.Contains(out, "connected:   yes") || strings.Contains(out, "no longer lists") {
		t.Fatalf("status:\n%s\nwant %q", out, wantLine)
	}
	if strings.Contains(out, b.Credential) {
		t.Fatal("status printed the credential")
	}

	// The parent dropped its copy (panel removal): a note.
	p.set(func(p *fakeParent) { p.pingCaps = nil })
	out, _, _ = run(t, (&fakeTTY{}).deps(dir), "agent", "status")
	if !strings.Contains(out, "the parent no longer lists dotfiles") {
		t.Fatalf("status without the parent's copy:\n%s", out)
	}

	// A binding file from before phase E (no "allowed") loads.
	old := p.binding("hub")
	odir := bound(t, old)
	raw = bindingBytes(t, odir)
	if bytes.Contains(raw, []byte(`"allowed"`)) {
		t.Fatalf("a binding without allowances writes the field: %s", raw)
	}
	out, _, err = run(t, (&fakeTTY{}).deps(odir), "agent", "status")
	if err != nil || !strings.Contains(out, "allowed:     none") {
		t.Fatalf("status of an old binding: %v\n%s", err, out)
	}
}

// hostileLabel is a parent label (and name) with control characters, an
// escape sequence that would clear the screen, a title change, a carriage
// return and a newline that would fake a line, and a bidirectional
// override. LoadBinding does not check the label; Join takes it from the
// parent unchecked.
const hostileLabel = "evil\x1b[2J\x1b]0;pwned\x07\r\nfake: line\u202e"

// checkEscaped fails when s holds anything of hostileLabel unescaped.
func checkEscaped(t *testing.T, what, s string) {
	t.Helper()
	if strings.ContainsAny(s, "\x1b\a\r\u202e") {
		t.Errorf("%s printed parent text unescaped: %q", what, s)
	}
	if strings.Contains(s, "\nfake") {
		t.Errorf("%s let the parent's text start a line: %q", what, s)
	}
	if !strings.Contains(s, `\x1b[2J`) {
		t.Errorf("%s did not show the escaped text: %q", what, s)
	}
}

// Every field the parent supplied, and every error text it answered, is
// printed escaped by allow, deny, status and leave.
func TestParentTextIsEscaped(t *testing.T) {
	p := newFakeParent(t)
	p.set(func(p *fakeParent) {
		p.capsStatus, p.pingStatus = http.StatusInternalServerError, http.StatusInternalServerError
		p.errText = "boom\x1b[2J\r\nfake: error"
	})
	b := p.binding(hostileLabel)
	b.Name = "kid\x1b[31m"

	// allow: the disclosure and the question (declined), then the error text
	// the parent answered (accepted).
	dir := bound(t, b)
	tty := &fakeTTY{terminal: true, answer: false}
	_, errOut, err := run(t, tty.deps(dir), "agent", "allow", "dotfiles")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "allow's disclosure", errOut)
	if len(tty.asked) != 1 {
		t.Fatal("no question")
	}
	checkEscaped(t, "allow's question", tty.asked[0])
	_, _, err = run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "dotfiles")
	if err == nil {
		t.Fatal("allow succeeded on a 500")
	}
	checkEscaped(t, "allow's error", err.Error())

	// deny: the label and the error text.
	ddir := withAllowance(t, b, time.Now().Add(-time.Hour))
	_, errOut, err = run(t, (&fakeTTY{}).deps(ddir), "agent", "deny", "dotfiles")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "deny", errOut)

	// status: the label, the name and the error text of the ping.
	out, _, err := run(t, (&fakeTTY{}).deps(dir), "agent", "status")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "status", out)
	if strings.Contains(out, "\x1b[31m") {
		t.Errorf("status printed the name unescaped: %q", out)
	}

	// leave: the error text of the leave call, the name and the label.
	_, errOut, err = run(t, (&fakeTTY{}).deps(dir), "agent", "leave")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "leave", errOut)
	if !strings.Contains(errOut, "could not notify the parent") {
		t.Fatalf("leave: %q", errOut)
	}
}
