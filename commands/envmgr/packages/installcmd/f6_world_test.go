package installcmd

// The machine of the `envmgr packages pending` tests (admin panel phase F,
// section 12): the install command's fake world (fake service, engine host,
// runner, terminal and person), plus an agent folder in a temp folder with a
// binding to a parent that is never reached, a request store on a fake clock,
// and stored requests planned by the agent's real planner
// (remoteplan.Planner, PlanOnly) over the same fakes. No real package
// manager, sudo, terminal, home folder or network is used.

import (
	"bytes"
	gocontext "context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/remoteplan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/spf13/cobra"
)

// hostileLabel is a parent label with an escape that would clear the screen,
// a title change, a carriage return and a newline that would fake a line, and
// a bidirectional override. LoadBinding does not check the label.
const hostileLabel = "evil\x1b[2J\x1b]0;pwned\x07\r\nfake: line‮"

type pendingWorld struct {
	*world
	t     *testing.T
	dir   string // the agent folder
	cred  string
	label string

	mu  sync.Mutex
	now time.Time
	// bins are binaries the fake Stat finds (absolute paths).
	bins map[string]bool

	pauses       int
	runLockWait  time.Duration
	afterRunLock func()
}

func newPendingWorld(t *testing.T) *pendingWorld {
	t.Helper()
	p := &pendingWorld{world: newWorld(t), t: t, dir: filepath.Join(t.TempDir(), "agent"), label: "hub",
		now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), bins: map[string]bool{}}
	p.bind("hub", true)
	return p
}

func (p *pendingWorld) clock() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now
}

func (p *pendingWorld) advance(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = p.now.Add(d)
}

// newCredential is a fresh binding credential.
func newCredential(t *testing.T) string {
	b := make([]byte, remote.SecretBytes)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// bind saves a new binding (a new credential: `join --force` to a parent
// labelled label) with or without the packages allowance.
func (p *pendingWorld) bind(label string, allowed bool) {
	p.t.Helper()
	p.cred, p.label = newCredential(p.t), label
	p.saveBinding(allowed)
}

// saveBinding writes the current binding again, with or without the packages
// allowance (`agent deny packages` removes it).
func (p *pendingWorld) saveBinding(allowed bool) {
	p.t.Helper()
	b := &remote.Binding{Parent: p.label, Addr: "127.0.0.1:7779", Fingerprint: remote.Fingerprint([]byte("a parent certificate")),
		Credential: p.cred, Name: "kid", Role: remote.RoleReadWrite, EnrolledAt: p.clock().Add(-48 * time.Hour)}
	if allowed {
		b.Allowed = []remote.LocalAllowance{{Cap: remote.CapPackages, Since: p.clock().Add(-24 * time.Hour)}}
	}
	if err := remote.SaveBinding(p.dir, b); err != nil {
		p.t.Fatal(err)
	}
}

// service is the world's service with p's binaries.
func (p *pendingWorld) service() *ipkg.Service {
	s := p.world.service()
	s.Stat = func(path string) (fs.FileInfo, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.bins[path] {
			return execInfo{fakeInfo{name: filepath.Base(path)}}, nil
		}
		return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
	}
	return s
}

// execInfo is an executable file.
type execInfo struct{ fakeInfo }

func (execInfo) Mode() fs.FileMode { return 0o755 }

// store is the request store as the agent and the pending commands see it.
func (p *pendingWorld) store() *pkgrequest.Store {
	s := remote.PackagesStore(p.dir)
	s.Now = p.clock
	return s
}

func newRequestID(t *testing.T) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// plan is the plan the agent computes for spec: the real planner, PlanOnly,
// over the world's fakes.
func (p *pendingWorld) plan(spec pkgrequest.Spec) pkgrequest.Plan {
	p.t.Helper()
	pl, err := (&remoteplan.Planner{Service: p.service(), Host: p.host()}).Plan(gocontext.Background(), spec)
	if err != nil {
		p.t.Fatalf("the agent's plan: %v", err)
	}
	return pl
}

// request stores a request for spec as the agent would after planning and
// reporting: awaiting_approval, the plan acknowledged by the parent.
func (p *pendingWorld) request(spec pkgrequest.Spec) pkgrequest.Record {
	p.t.Helper()
	pl := p.plan(spec)
	if pl.Steps.Empty() {
		p.t.Fatalf("the agent's plan has no step: %+v", pl)
	}
	return p.put(p.record(spec, &pl))
}

// record is a waiting record of spec with plan pl, received an hour ago.
func (p *pendingWorld) record(spec pkgrequest.Spec, pl *pkgrequest.Plan) pkgrequest.Record {
	at := p.clock().Add(-time.Hour)
	r := pkgrequest.Record{ID: newRequestID(p.t), BindingID: pkgrequest.BindingIDOf(p.cred), Rev: 1,
		State: pkgrequest.StatePlanning, Spec: spec, RequestedBy: "admin", ReceivedAt: at, ExpiresAt: at.Add(pkgrequest.Expiry)}
	if pl != nil {
		r.State, r.Rev, r.PlannedRev, r.ReportedRev, r.PlannedAt, r.Plan = pkgrequest.StateAwaitingApproval, 2, 2, 2, at.Add(time.Minute), pl
	}
	return r
}

// put adds r to the store.
func (p *pendingWorld) put(r pkgrequest.Record) pkgrequest.Record {
	p.t.Helper()
	if err := p.store().Update(func(recs []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		return append(recs, r), nil
	}); err != nil {
		p.t.Fatalf("storing the request: %v", err)
	}
	return r
}

// get reads the stored record id (no sweep).
func (p *pendingWorld) get(id string) pkgrequest.Record {
	p.t.Helper()
	r, err := p.store().Get(id)
	if err != nil {
		p.t.Fatalf("reading the request: %v", err)
	}
	return r
}

func (p *pendingWorld) storeBytes() []byte {
	b, err := os.ReadFile(filepath.Join(p.dir, pkgrequest.StoreFile))
	if err != nil {
		p.t.Fatal(err)
	}
	return b
}

// run runs `envmgr packages <args>` with the pending commands and install
// attached, as packages.go attaches them.
func (p *pendingWorld) run(args ...string) result {
	p.t.Helper()
	root := testRoot(p)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"packages"}, args...))
	err := root.Execute()
	return result{code: exitcode.Code(err), stdout: out.String(), stderr: errb.String(), err: err}
}

// testRoot is the command tree of one run: envmgr, packages, install and
// pending on p's fakes (fresh signal channels each time).
func testRoot(p *pendingWorld) *cobra.Command {
	w := p.world
	w.sigs = make(chan os.Signal, 4)
	w.handled = make(chan int, 8)
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true, SilenceUsage: true}
	parent := &cobra.Command{Use: "packages", SilenceErrors: true, SilenceUsage: true}
	parent.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return exitcode.New(exitcode.Refused, err) })
	root.AddCommand(parent)
	d := w.deps()
	d.service = func() (*ipkg.Service, error) { w.serviceCalls++; return p.service(), nil }
	attach(parent, d)
	attachPending(parent, pendingDeps{
		deps:     d,
		agentDir: func() (string, error) { return p.dir, nil },
		now:      p.clock,
		pause: func(out io.Writer) {
			p.pauses++
			_, _ = io.WriteString(out, "PAUSED\n")
		},
		runLockWait:  p.runLockWait,
		afterRunLock: p.afterRunLock,
	})
	return root
}

// flagNames are the long flag names in a cobra flag usage text, sorted.
func flagNames(usages string) []string {
	var names []string
	for _, f := range strings.Fields(usages) {
		if n, ok := strings.CutPrefix(f, "--"); ok && n != "" {
			names = append(names, strings.TrimRight(n, ","))
		}
	}
	slices.Sort(names)
	return names
}

// brewCaskMac is Homebrew's cask side on the Mac.
var brewCaskMac = platform.ManagerInfo{Manager: pkgid.BrewCask, Path: "/opt/homebrew/bin/brew", Usable: true}

// approve runs `pending approve <id>`.
func (p *pendingWorld) approve(id string, args ...string) result {
	p.t.Helper()
	return p.run(append([]string{"pending", "approve", id}, args...)...)
}

// install runs `packages install <args>` on the same machine.
func (p *pendingWorld) install(args ...string) result {
	p.t.Helper()
	return p.run(append([]string{"install"}, args...)...)
}

func groupsSpec(g ...string) pkgrequest.Spec { return pkgrequest.Spec{Groups: g} }
func namesSpec(n ...string) pkgrequest.Spec  { return pkgrequest.Spec{Names: n} }

// windowsUser is a Windows machine in a normal (not elevated) terminal with
// winget and choco.
func (p *pendingWorld) windowsUser() *pendingWorld {
	p.machine = platform.Machine{OS: "windows", Arch: "amd64"}
	p.managers = []platform.ManagerInfo{wingetInfo, chocoInfo}
	p.env = append([]string(nil), windowsEnv...)
	return p
}

// noProgram fails when the world's runner was asked anything.
func (p *pendingWorld) noProgram(what string) {
	p.t.Helper()
	if q, a := p.r.counts(); q != 0 || a != 0 {
		p.t.Fatalf("%s: %d queries and %d installers", what, q, a)
	}
}

// noInstaller fails when the world's runner started an installer.
func (p *pendingWorld) noInstaller(what string) {
	p.t.Helper()
	if _, a := p.r.counts(); a != 0 {
		p.t.Fatalf("%s: %d installers ran", what, a)
	}
}

// stateOf fails unless the stored record id is in state with reason.
func (p *pendingWorld) stateOf(id, state, reason string) pkgrequest.Record {
	p.t.Helper()
	r := p.get(id)
	if r.State != state || r.Reason != reason {
		p.t.Fatalf("request %s is %s/%s, want %s/%s", id[:8], r.State, r.Reason, state, reason)
	}
	return r
}

// before is the text of s before marker (all of s when it is not there).
func before(s, marker string) string {
	if i := strings.Index(s, marker); i >= 0 {
		return s[:i]
	}
	return s
}
