package remote

// Phase E, sections 3 and 6 of the design note and section 11 groups 1, 7, 8
// and 9: the child's dotfiles executor. Its checks run in order (allowance,
// role, privilege, registered repository, limits, deadline) before anything
// is done; it only ever works on the registered repository, never forces,
// never skips a restore, and answers with closed codes and shaped entries:
// no absolute path, no child free text, no remote URL.
//
// Everything runs in temp folders: a fake home, real home, envmgr home and
// repository, git with no system or user configuration. Real git runs only
// on throwaway repositories (skipped when git is missing); symlink tests skip
// where symlinks cannot be made (Windows without Developer Mode; run them in
// WSL).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// isolateHome points every home, configuration and git variable of this
// process at temp folders for the test, so nothing reads or writes the real
// ones (git reads no system or user configuration and uses no proxy).
func isolateHome(t *testing.T) {
	t.Helper()
	base := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA"} {
		d := filepath.Join(base, strings.ToLower(k))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, d)
	}
	global := filepath.Join(base, "gitconfig")
	if err := os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy", "GIT_SSH_COMMAND", "GIT_SSH", "GIT_ASKPASS", "SSH_ASKPASS"} {
		t.Setenv(k, "")
	}
	t.Setenv("ENVMGR_HOME", filepath.Join(base, "envmgr-home-unused"))
}

func writeTestFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func canSymlinkHere(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	f := filepath.Join(d, "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f, filepath.Join(d, "l")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
}

// dotWorld is a dotfiles setup in temp folders: a home with the repository
// inside it, a separate real home and envmgr home.
type dotWorld struct {
	root, home, realHome, envmgr, repo string
	svc                                dotfiles.Service
}

const zshV1 = "# zsh v1\n"

// newDotWorld makes a world whose repository holds .zshrc and a manifest with
// links (JSON objects), and registers it.
func newDotWorld(t *testing.T, links string) dotWorld {
	t.Helper()
	w := emptyDotWorld(t)
	writeTestFile(t, filepath.Join(w.repo, ".zshrc"), zshV1)
	writeTestFile(t, filepath.Join(w.repo, dotfiles.ManifestFile), `{"links": [`+links+`]}`)
	w.register(t)
	return w
}

// emptyDotWorld is a world with no repository yet.
func emptyDotWorld(t *testing.T) dotWorld {
	t.Helper()
	isolateHome(t)
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	w := dotWorld{root: root, home: filepath.Join(root, "home"), realHome: filepath.Join(root, "realhome"), envmgr: filepath.Join(root, "envmgr")}
	w.repo = filepath.Join(w.home, "dotfiles")
	for _, d := range []string{w.home, w.realHome, w.envmgr} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.svc = dotfiles.Service{Store: dotfiles.Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	return w
}

func (w dotWorld) register(t *testing.T) {
	t.Helper()
	if _, err := w.svc.Register(w.repo); err != nil {
		t.Fatal(err)
	}
}

func (w dotWorld) env(k string) string {
	if k == "HOME" || k == "USERPROFILE" {
		return w.home
	}
	return ""
}

// target is an allowed, unprivileged read-write target on w. Its allowance
// holds dotfiles only, so a dotfiles job that asked about another cap would be
// refused.
func (w dotWorld) target(role Role) Target {
	svc := w.svc
	return Target{Store: &profile.Store{Dir: w.envmgr}, Role: role, Allowance: onlyAllows(CapDotfiles), Dotfiles: &svc}
}

// onlyAllows is a Target.Allowance that allows exactly the cap c.
func onlyAllows(c string) func(string) (bool, error) {
	return func(asked string) (bool, error) { return asked == c, nil }
}

func homeRel(name string) string { return "~" + string(filepath.Separator) + name }

// leaks reports a field of d (Dest excepted: the manifest's own text) that
// holds one of the world's absolute folders.
func (w dotWorld) leaks(d *DotfilesResult) string {
	if d == nil {
		return ""
	}
	roots := []string{w.root, filepath.ToSlash(w.root), w.home, w.repo, w.envmgr}
	check := func(s string) bool {
		for _, r := range roots {
			if s != "" && strings.Contains(s, r) {
				return true
			}
		}
		return false
	}
	fields := []string{d.Mode, d.PlanID}
	if d.Repo != nil {
		fields = append(fields, d.Repo.Branch, d.Repo.Head, d.Repo.Upstream)
	}
	if d.Pulled != nil {
		fields = append(fields, d.Pulled.From, d.Pulled.To)
	}
	for _, e := range d.Entries {
		fields = append(fields, e.Src, e.Target, e.Name, e.Backup, e.State, e.Op, e.Reason)
		if filepath.IsAbs(e.Src) || filepath.IsAbs(e.Target) || strings.ContainsAny(e.Name+e.Backup, `/\:`) {
			return fmt.Sprintf("entry %+v", e)
		}
	}
	for _, f := range fields {
		if check(f) {
			return f
		}
	}
	return ""
}

// recBackend records what the executor asks of the dotfiles service and
// fails the test on any call outside the rules: a folder other than the
// registered one, Only, Force, NoRestore, an unhardened git run. Hooks change
// answers to drive the paths a real repository cannot.
type recBackend struct {
	t *testing.T

	mu         sync.Mutex
	inner      dotfilesBackend // the real backend of the latest job, under mu
	calls      []string
	planHook   func(*dotfiles.Plan)
	linkHook   func(opt dotfiles.LinkOptions, res *dotfiles.LinkResult, err *error)
	unlinkHook func(res *dotfiles.UnlinkResult, err *error)
	stateHook  func(st *dotfiles.RepoState, err *error)
	lockHook   func() // runs before the lock is taken
	pullErr    error
}

func recordBackend(t *testing.T) *recBackend {
	t.Helper()
	r := &recBackend{t: t}
	prev := dotfilesBackendFor
	dotfilesBackendFor = func(svc dotfiles.Service) dotfilesBackend {
		r.mu.Lock()
		r.inner = serviceBackend{svc}
		r.mu.Unlock()
		return r
	}
	t.Cleanup(func() { dotfilesBackendFor = prev })
	return r
}

// backend is the real backend under mu: an inventory collection sets it
// again for its job while a plan of an earlier collection may still run
// (the detail deadline leaves that plan running).
func (r *recBackend) backend() dotfilesBackend {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inner
}

func (r *recBackend) HomeDir() (string, error) { return r.backend().HomeDir() }

func (r *recBackend) LoadApplied() (dotfiles.Applied, error) { return r.backend().LoadApplied() }

func (r *recBackend) note(s string) {
	r.mu.Lock()
	r.calls = append(r.calls, s)
	r.mu.Unlock()
}

func (r *recBackend) took() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func (r *recBackend) reset() {
	r.mu.Lock()
	r.calls = nil
	r.mu.Unlock()
}

func (r *recBackend) has(call string) bool {
	for _, c := range r.took() {
		if c == call {
			return true
		}
	}
	return false
}

func (r *recBackend) checkGit(opt dotfiles.GitOptions) {
	if !opt.Hardened || !opt.NoPrompt || opt.Env == nil {
		r.t.Errorf("an unhardened git run: %+v", opt)
	}
	for _, kv := range opt.Env {
		if strings.HasPrefix(strings.ToUpper(kv), "GIT_CONFIG_PARAMETERS=") {
			r.t.Errorf("git run with %s", kv)
		}
	}
}

func (r *recBackend) RepoDir(dir string) (string, error) {
	if dir != "" {
		r.t.Errorf("RepoDir(%q)", dir)
	}
	r.note("repodir")
	return r.backend().RepoDir(dir)
}

func (r *recBackend) CheckRepoDir(dir string) error {
	r.note("checkrepo")
	return r.backend().CheckRepoDir(dir)
}

func (r *recBackend) Plan(dir string) (dotfiles.Plan, error) {
	if dir != "" {
		r.t.Errorf("Plan(%q)", dir)
	}
	r.note("plan")
	p, err := r.backend().Plan(dir)
	if r.planHook != nil && err == nil {
		r.planHook(&p)
	}
	return p, err
}

func (r *recBackend) RepoState(ctx context.Context, dir string, opt dotfiles.GitOptions) (dotfiles.RepoState, error) {
	if dir != "" {
		r.t.Errorf("RepoState(%q)", dir)
	}
	r.checkGit(opt)
	r.note("state")
	st, err := r.backend().RepoState(ctx, dir, opt)
	if r.stateHook != nil {
		r.stateHook(&st, &err)
	}
	return st, err
}

func (r *recBackend) Pull(ctx context.Context, dir string, out io.Writer, opt dotfiles.GitOptions) (string, error) {
	if dir != "" {
		r.t.Errorf("Pull(%q)", dir)
	}
	r.checkGit(opt)
	r.note("pull")
	if r.pullErr != nil {
		return "", r.pullErr
	}
	return r.backend().Pull(ctx, dir, out, opt)
}

func (r *recBackend) Link(ctx context.Context, opt dotfiles.LinkOptions) (dotfiles.LinkResult, error) {
	if opt.Dir != "" || opt.Only != nil {
		r.t.Errorf("Link with Dir %q or Only", opt.Dir)
	}
	if !opt.HoldSensitive || opt.Approve {
		r.t.Errorf("a parent's link must hold sensitive entries and never approve: %+v", opt)
	}
	switch {
	case opt.ExpectPlan != "":
		r.note("link:expect")
	case opt.WantPlanID:
		r.note("link:plan")
	case opt.DryRun:
		r.note("link:dry")
	default:
		r.t.Errorf("a link without a plan id: %+v", opt)
	}
	res, err := r.backend().Link(ctx, opt)
	if r.linkHook != nil {
		r.linkHook(opt, &res, &err)
	}
	return res, err
}

func (r *recBackend) Unlink(ctx context.Context, opt dotfiles.UnlinkOptions) (dotfiles.UnlinkResult, error) {
	if opt.Dir != "" || opt.Force || opt.NoRestore {
		r.t.Errorf("Unlink with %+v", opt)
	}
	if opt.DryRun {
		r.note("unlink:dry")
	} else {
		r.note("unlink")
	}
	res, err := r.backend().Unlink(ctx, opt)
	if r.unlinkHook != nil {
		r.unlinkHook(&res, &err)
	}
	return res, err
}

func (r *recBackend) Lock() (func(), error) {
	r.note("lock")
	if r.lockHook != nil {
		r.lockHook()
	}
	return r.backend().Lock()
}

func isReadOnlyRefusal(res Result) bool {
	want := readOnlyRefusal()
	return !res.OK && res.Code == want.Code && res.Error == want.Error && res.Dotfiles == nil
}

var dotfilesJobsAll = []Job{
	{Op: OpDotfilesStatus},
	{Op: OpDotfilesPlan},
	{Op: OpDotfilesPull},
	{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}},
	{Op: OpDotfilesUnlink},
}

// The refusals come in order, before the service is asked anything: no
// allowance (nil or no: not_granted; unreadable: locked, so the parent keeps
// its mirror; also for a read-only or privileged child), then the role for
// every op that Mutates, then the privilege. Validation runs before all of
// them and consults nothing.
func TestDotfilesExecRefusalOrder(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	rb := recordBackend(t)
	asked := 0
	allowances := []func(string) (bool, error){
		nil,
		func(string) (bool, error) { asked++; return false, nil },
		func(string) (bool, error) {
			asked++
			return false, errors.New("parent.json: unexpected end of JSON input")
		},
		func(string) (bool, error) { asked++; return true, errors.New("unreadable") },
		onlyAllows(CapPackages), // an allowance of another cap never passes
	}
	for _, j := range dotfilesJobsAll {
		for i, allow := range allowances {
			want := CodeNotGranted
			if i == 2 || i == 3 {
				want = CodeLocked
			}
			for _, role := range []Role{RoleReadWrite, RoleReadOnly} {
				tg := w.target(role)
				tg.Allowance, tg.Privileged = allow, i%2 == 0
				res := ExecuteJobContext(context.Background(), tg, j)
				if res.OK || res.Code != want || res.Dotfiles != nil || res.Error == "" {
					t.Fatalf("%s allowance %d role %s: %+v", j.Op, i, role, res)
				}
			}
		}
		tg := w.target(RoleReadOnly)
		res := ExecuteJobContext(context.Background(), tg, j)
		if j.Mutates() {
			if !isReadOnlyRefusal(res) {
				t.Fatalf("%s read-only: %+v", j.Op, res)
			}
			tg.Privileged = true // the role comes first
			if res := ExecuteJobContext(context.Background(), tg, j); !isReadOnlyRefusal(res) {
				t.Fatalf("%s read-only privileged: %+v", j.Op, res)
			}
		} else if !res.OK {
			t.Fatalf("%s is allowed read-only: %+v", j.Op, res)
		}
		for _, role := range []Role{RoleReadWrite, RoleReadOnly} {
			if role == RoleReadOnly && j.Mutates() {
				continue
			}
			tg := w.target(role)
			tg.Privileged = true
			res := ExecuteJobContext(context.Background(), tg, j)
			if res.OK || res.Code != CodePrivileged || res.Dotfiles != nil {
				t.Fatalf("%s privileged %s: %+v", j.Op, role, res)
			}
		}
	}
	for _, c := range rb.took() {
		if c != "repodir" && c != "checkrepo" && c != "plan" && c != "state" {
			t.Fatalf("a refused job reached the service: %v", rb.took())
		}
	}
	// only the read-only status ran
	rb.reset()
	before := asked
	for _, j := range []Job{
		{Op: OpDotfilesStatus, Args: JobArgs{Profile: "dev"}},
		{Op: OpDotfilesLink, Args: JobArgs{PlanID: "../../etc"}},
		{Op: OpDotfilesLink},
		{Op: OpDotfilesUnlink, Args: JobArgs{Copy: true}},
		{Op: "dotfiles.clone"},
		{Op: "dotfiles.register"},
	} {
		tg := w.target(RoleReadWrite)
		tg.Allowance = func(string) (bool, error) { asked++; return true, nil }
		if res := ExecuteJobContext(context.Background(), tg, j); res.OK || res.Dotfiles != nil || res.Code == CodeNotGranted {
			t.Fatalf("invalid %+v: %+v", j, res)
		}
	}
	if asked != before || len(rb.took()) != 0 {
		t.Fatalf("an invalid job consulted the allowance (%d) or the service (%v)", asked-before, rb.took())
	}
	// no dotfiles service at all
	if res := ExecuteJobContext(context.Background(), Target{Role: RoleReadWrite, Allowance: onlyAllows(CapDotfiles)}, Job{Op: OpDotfilesStatus}); res.OK || res.Dotfiles != nil {
		t.Fatalf("no service: %+v", res)
	}
}

// status shows the manifest's entries as written plus where they land, never
// an absolute path: "~"-relative inside the home, else only the base name.
func TestDotfilesExecStatusShape(t *testing.T) {
	w := emptyDotWorld(t)
	outside := filepath.ToSlash(filepath.Join(w.root, "elsewhere", "tool.conf"))
	writeTestFile(t, filepath.Join(w.repo, ".zshrc"), zshV1)
	writeTestFile(t, filepath.Join(w.repo, dotfiles.ManifestFile), `{"links": [{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "./conf/../.zshrc", "dest": "`+outside+`"}, {"src": ".zshrc", "dest": "~/.plan9rc", "os": ["plan9"]}, {"src": "gone", "dest": "~/.gone"}]}`)
	w.register(t)
	rb := recordBackend(t)
	res := ExecuteJobContext(context.Background(), w.target(RoleReadOnly), Job{Op: OpDotfilesStatus})
	if !res.OK || res.Dotfiles == nil || !res.Dotfiles.Registered {
		t.Fatalf("status: %+v", res)
	}
	d := res.Dotfiles
	if len(d.Entries) != 4 || d.PlanID != "" || d.Mode != "" {
		t.Fatalf("status: %+v", d)
	}
	want := []DotfilesEntry{
		{Src: ".zshrc", Dest: "~/.zshrc", Target: homeRel(".zshrc"), State: "missing"},
		{Src: ".zshrc", Dest: outside, Name: "tool.conf"},
		{Src: ".zshrc", Dest: "~/.plan9rc", Name: ".plan9rc", State: "skipped"},
		{Src: "gone", Dest: "~/.gone", Target: homeRel(".gone"), State: "src-missing"},
	}
	for i, e := range d.Entries {
		if i == 1 {
			want[1].State = e.State // missing or refused, as this system's guard says
			if e.State != "missing" && e.State != "refused" {
				t.Fatalf("outside entry: %+v", e)
			}
		}
		if e != want[i] {
			t.Fatalf("entry %d: %+v, want %+v", i, e, want[i])
		}
	}
	if leak := w.leaks(d); leak != "" {
		t.Fatalf("status leaks %q", leak)
	}
	if d.Repo != nil && (d.Repo.Git || d.Repo.Branch != "" || d.Repo.Head != "") {
		t.Fatalf("a plain folder's repo block: %+v", d.Repo)
	}
	if rb.has("lock") || rb.has("link:dry") {
		t.Fatalf("status calls: %v", rb.took())
	}
	if resultChangedChild(Job{Op: OpDotfilesStatus}, res) {
		t.Fatal("status changed the child")
	}
}

// No repository, an invalid manifest, a registered folder the checks refuse
// now (a registration from before the check): closed codes, no block, and
// nothing beyond the check ran. unlink works on the record without any.
func TestDotfilesExecRepositoryRefusals(t *testing.T) {
	w := emptyDotWorld(t)
	rb := recordBackend(t)
	for _, j := range dotfilesJobsAll {
		res := ExecuteJobContext(context.Background(), w.target(RoleReadWrite), j)
		if j.Op == OpDotfilesUnlink {
			if !res.OK || res.Dotfiles == nil || res.Dotfiles.Registered || res.Dotfiles.Recorded != 0 || len(res.Dotfiles.Entries) != 0 {
				t.Fatalf("unlink with no repository: %+v", res)
			}
			continue
		}
		if res.OK || res.Code != CodeNoRepository || res.Dotfiles != nil || res.Error != dotfilesTexts[CodeNoRepository] {
			t.Fatalf("%s with no repository: %+v", j.Op, res)
		}
	}

	w = newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	writeTestFile(t, filepath.Join(w.repo, dotfiles.ManifestFile), `{"links": [ {"src": ".zshrc"`)
	for _, op := range []string{OpDotfilesStatus, OpDotfilesPlan} {
		res := ExecuteJobContext(context.Background(), w.target(RoleReadWrite), Job{Op: op})
		if res.OK || res.Code != CodeManifestInvalid || res.Dotfiles != nil || strings.Contains(res.Error, w.repo) {
			t.Fatalf("%s with a broken manifest: %+v", op, res)
		}
	}
	if res := ExecuteJobContext(context.Background(), w.target(RoleReadWrite), Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}}); res.Code != CodeManifestInvalid {
		t.Fatalf("link with a broken manifest: %+v", res)
	}

	for i := 0; i < 4; i++ {
		w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
		dir := []string{w.home, w.envmgr, w.root, filepath.Join(w.envmgr, "dotfiles")}[i]
		if err := w.svc.Store.SaveConfig(dotfiles.Config{Dir: dir}); err != nil {
			t.Fatal(err)
		}
		rb.reset()
		for _, j := range dotfilesJobsAll {
			res := ExecuteJobContext(context.Background(), w.target(RoleReadWrite), j)
			if j.Op == OpDotfilesUnlink {
				if !res.OK {
					t.Fatalf("unlink with a refused folder: %+v", res)
				}
				continue
			}
			if res.OK || res.Code != CodeRepoRefused || res.Dotfiles != nil || strings.Contains(res.Error, dir) {
				t.Fatalf("%s in %s: %+v", j.Op, dir, res)
			}
		}
		for _, c := range rb.took() {
			switch c {
			case "repodir", "checkrepo", "unlink", "unlink:dry":
			case "lock": // a pull checks the folder under the dotfiles lock
			default:
				t.Fatalf("a refused folder reached %q: %v", c, rb.took())
			}
		}
	}
}

// plan writes nothing and issues an id; link applies only that plan (also
// its mode); a plan that changed meanwhile is refused with the new plan and
// nothing written. Copy mode, so it runs everywhere.
// approveAll approves the manifest as the person at the machine would, with
// `envmgr dotfiles link`, then takes the links away again: only the approval
// stays.
func (w dotWorld) approveAll(t *testing.T) {
	t.Helper()
	p, err := w.svc.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Link(context.Background(), dotfiles.LinkOptions{Copy: true, Approve: true}); err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items {
		if err := os.Remove(it.Dest); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.svc.Store.SaveApplied(p.Applied); err != nil {
		t.Fatal(err)
	}
}

// A parent never links a sensitive destination nobody approved on this
// machine: the plan says so, the link leaves it alone, and the plan id covers
// it. Other entries are linked, but nothing a parent does approves an entry.
func TestDotfilesExecHoldsUnapprovedSensitive(t *testing.T) {
	const links = `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/notes.txt"}`
	w := newDotWorld(t, links)
	recordBackend(t)
	tg := w.target(RoleReadWrite)
	plan := func() *DotfilesResult {
		t.Helper()
		res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}})
		if !res.OK || res.Dotfiles == nil || len(res.Dotfiles.Entries) != 2 {
			t.Fatalf("plan: %+v", res)
		}
		accepted(t, Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}, res)
		return res.Dotfiles
	}

	d := plan()
	if e := d.Entries[0]; e.Op != "failed" || !e.Failed || e.Reason != dotfiles.ReasonNeedsApproval {
		t.Fatalf("sensitive entry in the plan: %+v", e)
	}
	if e := d.Entries[1]; e.Op != "would-copied" || e.Failed {
		t.Fatalf("ordinary entry in the plan: %+v", e)
	}
	held := d.PlanID
	link := func(id string) *DotfilesResult {
		t.Helper()
		job := Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id, Copy: true}}
		res := ExecuteJobContext(context.Background(), tg, job)
		if res.Dotfiles == nil || len(res.Dotfiles.Entries) != 2 {
			t.Fatalf("link: %+v", res)
		}
		accepted(t, job, res)
		return res.Dotfiles
	}
	d = link(held)
	if e := d.Entries[0]; e.Op != "failed" || e.Reason != dotfiles.ReasonNeedsApproval {
		t.Fatalf("sensitive entry in the link: %+v", e)
	}
	if _, err := os.Lstat(filepath.Join(w.home, ".zshrc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the sensitive destination was written (%v)", err)
	}
	if got := readTestFile(t, filepath.Join(w.home, "notes.txt")); got != zshV1 {
		t.Fatalf("the ordinary entry was not linked: %q", got)
	}
	if _, ok, err := w.svc.Store.LoadApproval(); ok || err != nil {
		t.Fatalf("a parent's link recorded an approval (%v)", err)
	}

	// approved on the machine: a new plan with a new id, which links it
	w2 := newDotWorld(t, links)
	w2.approveAll(t)
	tg = w2.target(RoleReadWrite)
	d = plan()
	if d.Entries[0].Op != "would-copied" || d.Entries[0].Failed || d.PlanID == held {
		t.Fatalf("approved entry in the plan: %+v", d)
	}
	if e := link(d.PlanID).Entries[0]; e.Op != "copied" || e.Failed {
		t.Fatalf("approved entry in the link: %+v", e)
	}
}

// The plan and link flow of an approved manifest.
func TestDotfilesExecPlanThenLinkCopy(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	w.approveAll(t)
	writeTestFile(t, filepath.Join(w.home, ".zshrc"), "mine\n")
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)

	planJob := Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}
	res := ExecuteJobContext(context.Background(), tg, planJob)
	if !res.OK || res.Dotfiles == nil || !dotfiles.ValidPlanID(res.Dotfiles.PlanID) || res.Dotfiles.Mode != DotfilesModeCopy {
		t.Fatalf("plan: %+v", res)
	}
	id := res.Dotfiles.PlanID
	if e := res.Dotfiles.Entries; len(e) != 1 || e[0].Op != "would-copied" || e[0].State != "conflict" || e[0].Target != homeRel(".zshrc") || e[0].Failed {
		t.Fatalf("plan entries: %+v", e)
	}
	if got := readTestFile(t, filepath.Join(w.home, ".zshrc")); got != "mine\n" || resultChangedChild(planJob, res) {
		t.Fatalf("plan wrote: %q", got)
	}
	if leak := w.leaks(res.Dotfiles); leak != "" {
		t.Fatalf("plan leaks %q", leak)
	}
	if !rb.has("link:plan") || rb.has("link:expect") || rb.has("lock") {
		t.Fatalf("plan calls: %v", rb.took())
	}
	// the plan's id names its mode: a link plan's id is another one
	if res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesPlan}); !res.OK || res.Dotfiles.Mode != DotfilesModeLink || res.Dotfiles.PlanID == id {
		t.Fatalf("link-mode plan: %+v", res.Dotfiles)
	}
	if res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id}}); res.Code != CodePlanChanged {
		t.Fatalf("a copy plan applied as links: %+v", res)
	}
	if got := readTestFile(t, filepath.Join(w.home, ".zshrc")); got != "mine\n" {
		t.Fatalf("a refused link wrote: %q", got)
	}

	// the manifest changes between plan and link
	writeTestFile(t, filepath.Join(w.repo, dotfiles.ManifestFile), `{"links": [{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.added"}]}`)
	linkJob := Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id, Copy: true}}
	res = ExecuteJobContext(context.Background(), tg, linkJob)
	if res.OK || res.Code != CodePlanChanged || res.Dotfiles == nil || !dotfiles.ValidPlanID(res.Dotfiles.PlanID) || res.Dotfiles.PlanID == id || len(res.Dotfiles.Entries) != 2 {
		t.Fatalf("changed plan: %+v", res)
	}
	if _, err := os.Lstat(filepath.Join(w.home, ".added")); !errors.Is(err, os.ErrNotExist) || resultChangedChild(linkJob, res) {
		t.Fatalf("a changed plan wrote (%v)", err)
	}
	id = res.Dotfiles.PlanID

	linkJob.Args.PlanID = id
	res = ExecuteJobContext(context.Background(), tg, linkJob)
	if !res.OK || res.Dotfiles == nil || res.Dotfiles.PlanID != id || res.Dotfiles.Mode != DotfilesModeCopy {
		t.Fatalf("link: %+v", res)
	}
	e := res.Dotfiles.Entries
	if len(e) != 2 || e[0].Op != "copied" || e[1].Op != "copied" || e[0].Backup == "" || e[1].Backup != "" {
		t.Fatalf("link entries: %+v", e)
	}
	if !strings.HasPrefix(e[0].Backup, ".zshrc") {
		t.Fatalf("backup name: %q", e[0].Backup)
	}
	if got := readTestFile(t, filepath.Join(w.home, ".zshrc")); got != zshV1 || !resultChangedChild(linkJob, res) {
		t.Fatalf("after link: %q", got)
	}
	if leak := w.leaks(res.Dotfiles); leak != "" {
		t.Fatalf("link leaks %q", leak)
	}
	// the pre-check (a dry run without an id) ran before the apply
	calls := rb.took()
	if i, j := indexOf(calls, "link:dry"), lastIndexOf(calls, "link:expect"); i < 0 || j < i {
		t.Fatalf("link calls: %v", calls)
	}

	// unlink keeps copies (never Force) and names backups by base name
	unlinkJob := Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}
	res = ExecuteJobContext(context.Background(), tg, unlinkJob)
	if !res.OK || res.Dotfiles == nil || res.Dotfiles.Recorded != 2 || len(res.Dotfiles.Entries) != 2 || resultChangedChild(unlinkJob, res) {
		t.Fatalf("unlink dry run: %+v", res)
	}
	for _, e := range res.Dotfiles.Entries {
		if e.Op != "kept" || e.Reason != dotfiles.ReasonCopyKept || e.Src != ".zshrc" || e.Dest != "" || e.State != "" || e.Failed {
			t.Fatalf("unlink entry: %+v", e)
		}
	}
	if b := res.Dotfiles.Entries[0].Backup; b == "" || strings.ContainsAny(b, `/\`) {
		t.Fatalf("unlink backup: %q", b)
	}
	unlinkJob.Args.DryRun = false
	res = ExecuteJobContext(context.Background(), tg, unlinkJob)
	if !res.OK || resultChangedChild(unlinkJob, res) || readTestFile(t, filepath.Join(w.home, ".zshrc")) != zshV1 {
		t.Fatalf("unlink of copies: %+v", res)
	}
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

func lastIndexOf(list []string, s string) int {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i] == s {
			return i
		}
	}
	return -1
}

// In link mode the plan links, unlink removes the link and restores the
// backup.
func TestDotfilesExecLinkUnlinkSymlinks(t *testing.T) {
	canSymlinkHere(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	w.approveAll(t)
	writeTestFile(t, filepath.Join(w.home, ".zshrc"), "mine\n")
	tg := w.target(RoleReadWrite)
	res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesPlan})
	if !res.OK {
		t.Fatalf("plan: %+v", res)
	}
	link := Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: res.Dotfiles.PlanID}}
	res = ExecuteJobContext(context.Background(), tg, link)
	if !res.OK || len(res.Dotfiles.Entries) != 1 || res.Dotfiles.Entries[0].Op != "linked" || !resultChangedChild(link, res) {
		t.Fatalf("link: %+v", res)
	}
	if fi, err := os.Lstat(filepath.Join(w.home, ".zshrc")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not a link: %v", err)
	}
	unlink := Job{Op: OpDotfilesUnlink}
	res = ExecuteJobContext(context.Background(), tg, unlink)
	if !res.OK || len(res.Dotfiles.Entries) != 1 || res.Dotfiles.Entries[0].Op != "unlinked+restored" || !resultChangedChild(unlink, res) {
		t.Fatalf("unlink: %+v", res)
	}
	if got := readTestFile(t, filepath.Join(w.home, ".zshrc")); got != "mine\n" {
		t.Fatalf("not restored: %q", got)
	}
	if leak := w.leaks(res.Dotfiles); leak != "" {
		t.Fatalf("unlink leaks %q", leak)
	}
}

// Over the limits (501 entries, a field over 1024 bytes) every op refuses
// with plan_too_large before it acts: no id, no link, no unlink.
func TestDotfilesExecPlanTooLarge(t *testing.T) {
	var links []string
	for i := 0; i < dotfilesMaxEntries+1; i++ {
		links = append(links, fmt.Sprintf(`{"src": ".zshrc", "dest": "~/many/f%03d"}`, i))
	}
	w := newDotWorld(t, strings.Join(links, ","))
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	for _, j := range []Job{{Op: OpDotfilesStatus}, {Op: OpDotfilesPlan}, {Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID, Copy: true}}} {
		res := ExecuteJobContext(context.Background(), tg, j)
		if res.OK || res.Code != CodePlanTooLarge || res.Dotfiles != nil {
			t.Fatalf("%s with 501 entries: %+v", j.Op, res)
		}
	}
	if rb.has("link:plan") || rb.has("link:expect") {
		t.Fatalf("a plan over the limits went on: %v", rb.took())
	}
	if _, err := os.Stat(filepath.Join(w.home, "many")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("written: %v", err)
	}

	// a long field: a manifest text over 1024 bytes
	w = newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	long := "~/" + strings.Repeat("x", dotfilesMaxStringBytes)
	rb.planHook = func(p *dotfiles.Plan) { p.Items[0].Link.Dest = long }
	rb.linkHook = func(opt dotfiles.LinkOptions, res *dotfiles.LinkResult, err *error) {
		if opt.DryRun && len(res.Actions) > 0 {
			res.Actions[0].Item.Link.Dest = long
		}
	}
	rb.reset()
	tg = w.target(RoleReadWrite)
	for _, j := range []Job{{Op: OpDotfilesStatus}, {Op: OpDotfilesPlan}, {Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}}} {
		res := ExecuteJobContext(context.Background(), tg, j)
		if res.OK || res.Code != CodePlanTooLarge || res.Dotfiles != nil {
			t.Fatalf("%s with a long field: %+v", j.Op, res)
		}
	}
	if rb.has("link:expect") {
		t.Fatalf("link went on: %v", rb.took())
	}
	rb.planHook, rb.linkHook = nil, nil

	// unlink: a record over the limits
	var rec dotfiles.Applied
	for i := 0; i < dotfilesMaxEntries+1; i++ {
		rec.Links = append(rec.Links, dotfiles.AppliedLink{Src: filepath.Join(w.repo, ".zshrc"), Dest: filepath.Join(w.home, fmt.Sprintf("r%03d", i)), Mode: "link"})
	}
	if err := w.svc.Store.SaveApplied(rec); err != nil {
		t.Fatal(err)
	}
	rb.reset()
	for _, dry := range []bool{true, false} {
		res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: dry}})
		if res.OK || res.Code != CodePlanTooLarge || res.Dotfiles != nil {
			t.Fatalf("unlink with 501 records: %+v", res)
		}
	}
	if rb.has("unlink") || rb.has("unlink:dry") {
		t.Fatalf("unlink went on: %v", rb.took())
	}
}

// A run the deadline stopped part-way answers stopped with the entries done;
// it counts as a change when one of them changed the child.
func TestDotfilesExecStopped(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
	w.approveAll(t)
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}})
	if !res.OK {
		t.Fatalf("plan: %+v", res)
	}
	id := res.Dotfiles.PlanID
	rb.linkHook = func(opt dotfiles.LinkOptions, res *dotfiles.LinkResult, err *error) {
		if opt.ExpectPlan != "" && *err == nil {
			res.Actions = res.Actions[:1]
			*err = fmt.Errorf("stopped after 1 of 2 entries: %w", context.DeadlineExceeded)
		}
	}
	link := Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id, Copy: true}}
	res = ExecuteJobContext(context.Background(), tg, link)
	if res.OK || res.Code != CodeStopped || res.Dotfiles == nil || len(res.Dotfiles.Entries) != 1 || res.Dotfiles.Entries[0].Op != "copied" {
		t.Fatalf("stopped link: %+v", res)
	}
	if !resultChangedChild(link, res) || strings.Contains(res.Error, "deadline") {
		t.Fatalf("stopped link: changed %v, error %q", resultChangedChild(link, res), res.Error)
	}
	rb.linkHook = nil
	rb.unlinkHook = func(res *dotfiles.UnlinkResult, err *error) {
		res.Actions = res.Actions[:1]
		*err = fmt.Errorf("stopped after 1 of 2 entries: %w", context.DeadlineExceeded)
	}
	unlink := Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}
	res = ExecuteJobContext(context.Background(), tg, unlink)
	if res.Code != CodeStopped || len(res.Dotfiles.Entries) != 1 || resultChangedChild(unlink, res) {
		t.Fatalf("stopped dry unlink: %+v", res)
	}
	// a context that is already over stops before anything
	rb.unlinkHook = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res = ExecuteJobContext(ctx, tg, Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id, Copy: true}})
	if res.OK || res.Code != CodeStopped {
		t.Fatalf("cancelled link: %+v", res)
	}
}

// Every error of internal/dotfiles maps to its code with the child's fixed
// text; the cause (a path, git's words) never travels. An error without a
// code is the generic failure without a code.
func TestDotfilesCodeOf(t *testing.T) {
	secret := filepath.Join(string(filepath.Separator)+"home", "someone", "secret-path")
	for _, tc := range []struct {
		err  error
		code string
	}{
		{dotfiles.ErrPlanChanged, CodePlanChanged},
		{dotfiles.ErrLocked, CodeLocked},
		{dotfiles.ErrNoRepository, CodeNoRepository},
		{dotfiles.ErrManifestInvalid, CodeManifestInvalid},
		{ErrDotfilesTooLarge, CodePlanTooLarge},
		{dotfiles.ErrHooksDirNotEmpty, CodeHooksDirNotEmpty},
		{dotfiles.ErrGitMissing, CodeGitMissing},
		{dotfiles.ErrNotGit, CodeNotGit},
		{dotfiles.ErrNoUpstream, CodeNoUpstream},
		{dotfiles.ErrRepoDirty, CodeRepoDirty},
		{dotfiles.ErrRemoteHelperRemote, CodeRemoteRefused},
		{dotfiles.ErrRemoteUploadPack, CodeRemoteRefused},
		{dotfiles.ErrGitTimeout, CodeGitTimeout},
		{dotfiles.ErrGitFailed, CodeGitFailed},
		{dotfiles.ErrHookConfigured, CodeGitFailed},
		{context.DeadlineExceeded, CodeStopped},
		{context.Canceled, CodeStopped},
		{errors.New("permission denied"), ""},
	} {
		err := fmt.Errorf("%s: %w", secret, tc.err)
		if got := dotfilesCodeOf(err); got != tc.code {
			t.Fatalf("%v: %q, want %q", tc.err, got, tc.code)
		}
		res := failWith(err)
		if res.OK || res.Code != tc.code || res.Error == "" || strings.Contains(res.Error, "secret-path") || res.Dotfiles != nil {
			t.Fatalf("%v: %+v", tc.err, res)
		}
		if tc.code != "" && (res.Error != dotfilesTexts[tc.code] || !isDotfilesCode(tc.code)) {
			t.Fatalf("%v: text %q", tc.err, res.Error)
		}
	}
	for code := range dotfilesTexts {
		if !isDotfilesCode(code) {
			t.Fatalf("text for a code a hub refuses: %s", code)
		}
	}
}

// The agent log gets one line per dotfiles job: op, plan id prefix, mode,
// counts and code, nothing the parent sent, no path, no entry name.
func TestDotfilesJobLine(t *testing.T) {
	id := strings.Repeat("ab", 32)
	line := dotfilesJobLine(Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id, Copy: true}}, Result{OK: true, Dotfiles: &DotfilesResult{Mode: "copy", PlanID: id, Entries: []DotfilesEntry{{Op: "copied", Src: ".ssh/config"}, {Op: "ok"}, {Op: "failed", Failed: true, Reason: "other"}}}})
	if line != "parent op=dotfiles.link plan="+id[:12]+" mode=copy changed=1 failed=1 code=- ok=true" {
		t.Fatalf("line %q", line)
	}
	line = dotfilesJobLine(Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, Result{OK: true, Dotfiles: &DotfilesResult{Entries: []DotfilesEntry{{Op: "unlinked+would-restore"}}}})
	if line != "parent op=dotfiles.unlink plan=- mode=- changed=0 failed=0 code=- ok=true" {
		t.Fatalf("dry unlink %q", line)
	}
	line = dotfilesJobLine(Job{Op: OpDotfilesPull}, Result{OK: true, Dotfiles: &DotfilesResult{Pulled: &DotfilesPulled{From: "aaaaaaaaaaaa", To: "bbbbbbbbbbbb"}}})
	if line != "parent op=dotfiles.pull plan=- mode=- changed=1 failed=0 code=- ok=true" {
		t.Fatalf("pull %q", line)
	}
	line = dotfilesJobLine(Job{Op: "dotfiles.evil$(rm)", Args: JobArgs{PlanID: "../../x"}}, Result{Error: "x", Code: "evil code"})
	if line != "parent op=unknown plan=- mode=- changed=0 failed=0 code=- ok=false" {
		t.Fatalf("hostile %q", line)
	}
}

// The running agent: the allowance is read from parent.json for every job
// and needs the running credential (an allowance only in memory, or one for
// another binding, does not count); results are posted; a change marks the
// inventory dirty, a status, plan or dry run does not; one log line per job.
func TestDotfilesAgentLoop(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	w.approveAll(t)
	h := newFakeHub(t)
	b := h.binding(CapInventory)
	dir := bound(t, b)
	buf := &syncBuf{}
	a, err := NewAgent(b, &profile.Store{Dir: w.envmgr}, log.New(buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.HostsFile = &svc, false, tempHosts(t)

	run := func(body string) Result {
		t.Helper()
		h.set(func(h *fakeHub) { h.jobs = append(h.jobs, body) })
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
	dirty := func() bool {
		select {
		case <-a.InventoryDirtyCh:
			return true
		default:
			return false
		}
	}
	status := `{"id":"%ID%","op":"dotfiles.status"}`

	// no binding folder: refused
	if res := run(status); res.Code != CodeNotGranted {
		t.Fatalf("no binding folder: %+v", res)
	}
	a.BindingDir = dir
	if res := run(status); res.Code != CodeNotGranted {
		t.Fatalf("no allowance: %+v", res)
	}
	a.b.setAllowance(CapDotfiles, time.Now()) // in memory only
	if res := run(status); res.Code != CodeNotGranted {
		t.Fatalf("an in-memory allowance counted: %+v", res)
	}
	a.b.Allowed = nil
	other := h.binding()
	other.setAllowance(CapDotfiles, time.Now())
	if err := SaveBinding(dir, other); err != nil {
		t.Fatal(err)
	}
	if res := run(status); res.Code != CodeNotGranted {
		t.Fatalf("another binding's allowance counted: %+v", res)
	}
	if err := SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	writeAllowance(t, dir, CapDotfiles, time.Now())

	res := run(status)
	if !res.OK || res.Dotfiles == nil || len(res.Dotfiles.Entries) != 1 || dirty() {
		t.Fatalf("status: %+v", res)
	}
	res = run(`{"id":"%ID%","op":"dotfiles.plan","args":{"copy":true}}`)
	if !res.OK || dirty() {
		t.Fatalf("plan: %+v", res)
	}
	res = run(`{"id":"%ID%","op":"dotfiles.link","args":{"planId":"` + res.Dotfiles.PlanID + `","copy":true}}`)
	if !res.OK || res.Dotfiles.Entries[0].Op != "copied" || !dirty() {
		t.Fatalf("link: %+v", res)
	}
	res = run(`{"id":"%ID%","op":"dotfiles.unlink","args":{"dryRun":true}}`)
	if !res.OK || dirty() {
		t.Fatalf("unlink dry run: %+v", res)
	}
	// hostile bodies: invalid arguments are refused before the allowance
	for _, body := range []string{
		`{"id":"%ID%","op":"dotfiles.status","args":{"profile":"dev"}}`,
		`{"id":"%ID%","op":"dotfiles.link","args":{"planId":"../../../etc/passwd"}}`,
		`{"id":"%ID%","op":"dotfiles.clone","args":{}}`,
	} {
		if res := run(body); res.OK || res.Dotfiles != nil {
			t.Fatalf("%s: %+v", body, res)
		}
	}
	// privileged
	a.Privileged = true
	if res := run(status); res.Code != CodePrivileged {
		t.Fatalf("privileged: %+v", res)
	}
	a.Privileged = false
	// deny on this machine: the next job is refused
	if res, err := DenyLocalCap(context.Background(), dir, CapDotfiles); err != nil || !res.Removed {
		t.Fatal(err)
	}
	if res := run(status); res.Code != CodeNotGranted {
		t.Fatalf("after deny: %+v", res)
	}

	lineRe := regexp.MustCompile(`^parent op=(dotfiles\.(status|plan|pull|link|unlink)|unknown) plan=(-|[0-9a-f]{12}) mode=(-|link|copy) changed=\d+ failed=\d+ code=(-|[a-z_]+) ok=(true|false)$`)
	n := 0
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if !strings.HasPrefix(l, "parent op=dotfiles") && !strings.HasPrefix(l, "parent op=unknown") {
			continue
		}
		n++
		if !lineRe.MatchString(l) {
			t.Fatalf("log line %q", l)
		}
	}
	if n < 12 {
		t.Fatalf("%d dotfiles log lines:\n%s", n, buf.String())
	}
	for _, bad := range []string{w.root, filepath.ToSlash(w.root), ".zshrc", "passwd", "profile"} {
		if strings.Contains(buf.String(), bad) {
			t.Fatalf("the agent log holds %q:\n%s", bad, buf.String())
		}
	}
}

// gitRun runs git in dir with the test's isolated configuration.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "safe.directory=*", "-c", "user.name=t", "-c", "user.email=t@t", "-c", "init.defaultBranch=main", "-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// gitDotWorld is a world whose repository is a clone of an upstream on this
// machine (main, tracking origin/main), registered and approved.
func gitDotWorld(t *testing.T) (w dotWorld, upstream string) {
	t.Helper()
	needGit(t)
	w = emptyDotWorld(t)
	upstream = filepath.Join(w.root, "upstream")
	writeTestFile(t, filepath.Join(upstream, ".zshrc"), zshV1)
	writeTestFile(t, filepath.Join(upstream, dotfiles.ManifestFile), `{"links": [{"src": ".zshrc", "dest": "~/.zshrc"}]}`)
	gitRun(t, upstream, "init", "-q")
	gitRun(t, upstream, "checkout", "-q", "-B", "main")
	gitRun(t, upstream, "add", "-A")
	gitRun(t, upstream, "commit", "-qm", "one")
	// envmgr's git reads the system configuration, where Git for Windows sets
	// core.autocrlf=true; the clone keeps the files as committed
	gitRun(t, w.root, "clone", "-q", "-c", "core.autocrlf=false", "--branch", "main", upstream, w.repo)
	w.register(t)
	w.approveAll(t)
	return w, upstream
}

// A remote pull fast-forwards the registered clone under the dotfiles lock,
// hardened, and says where HEAD moved; in link mode the linked file shows
// the pulled content. Its guards refuse a dirty tree, a branch without
// upstream and a plain folder.
func TestDotfilesExecPullReal(t *testing.T) {
	w, upstream := gitDotWorld(t)
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	symlinks := true
	if d := t.TempDir(); os.Symlink(filepath.Join(d, "x"), filepath.Join(d, "l")) != nil {
		symlinks = false
	}
	res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: !symlinks}})
	if !res.OK || res.Dotfiles.Repo == nil || !res.Dotfiles.Repo.Git || res.Dotfiles.Repo.Branch != "main" || res.Dotfiles.Repo.Upstream != "origin/main" || len(res.Dotfiles.Repo.Head) != dotfilesShortHex {
		t.Fatalf("plan: %+v %+v", res, res.Dotfiles)
	}
	if res = ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: res.Dotfiles.PlanID, Copy: !symlinks}}); !res.OK {
		t.Fatalf("link: %+v", res)
	}
	writeTestFile(t, filepath.Join(upstream, ".zshrc"), "# zsh v2\n")
	gitRun(t, upstream, "commit", "-qam", "two")
	want := gitRun(t, upstream, "rev-parse", "HEAD")[:dotfilesShortHex]

	buf := &syncBuf{}
	ctx := withDotfilesLog(context.Background(), log.New(buf, "", 0))
	pull := Job{Op: OpDotfilesPull}
	rb.reset()
	res = ExecuteJobContext(ctx, tg, pull)
	if !res.OK || res.Dotfiles == nil || res.Dotfiles.Pulled == nil || res.Dotfiles.Pulled.To != want || res.Dotfiles.Pulled.From == want || len(res.Dotfiles.Pulled.From) != dotfilesShortHex {
		t.Fatalf("pull: %+v %+v", res, res.Dotfiles)
	}
	if r := res.Dotfiles.Repo; r == nil || r.Head != want || r.Behind != 0 || r.Dirty != 0 {
		t.Fatalf("repo after pull: %+v", r)
	}
	if !resultChangedChild(pull, res) {
		t.Fatal("a pull that moved HEAD did not change the child")
	}
	if calls := rb.took(); indexOf(calls, "lock") < 0 || indexOf(calls, "lock") > indexOf(calls, "state") {
		t.Fatalf("pull calls: %v", calls)
	}
	if got := readTestFile(t, filepath.Join(w.repo, ".zshrc")); got != "# zsh v2\n" {
		t.Fatalf("the pulled file holds %q", got)
	}
	if symlinks && readTestFile(t, filepath.Join(w.home, ".zshrc")) != "# zsh v2\n" {
		t.Fatal("the linked file does not show the pulled content")
	}
	if !strings.Contains(buf.String(), "dotfiles git: ") {
		t.Fatalf("git's output is not in the agent log: %q", buf.String())
	}
	if leak := w.leaks(res.Dotfiles); leak != "" {
		t.Fatalf("pull leaks %q", leak)
	}
	// up to date: no change
	if res = ExecuteJobContext(ctx, tg, pull); !res.OK || res.Dotfiles.Pulled.From != res.Dotfiles.Pulled.To || resultChangedChild(pull, res) {
		t.Fatalf("second pull: %+v", res.Dotfiles)
	}
	// a pull while `envmgr dotfiles` holds the lock
	unlock, err := w.svc.Store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if res = ExecuteJobContext(ctx, tg, pull); res.Code != CodeLocked {
		t.Fatalf("locked: %+v", res)
	}
	unlock()
	// guards
	writeTestFile(t, filepath.Join(w.repo, dotfiles.ManifestFile), `{"links": []}`)
	if res = ExecuteJobContext(ctx, tg, pull); res.Code != CodeRepoDirty || res.Dotfiles != nil {
		t.Fatalf("dirty: %+v", res)
	}
	gitRun(t, w.repo, "checkout", "--", dotfiles.ManifestFile)
	gitRun(t, w.repo, "branch", "--unset-upstream")
	if res = ExecuteJobContext(ctx, tg, pull); res.Code != CodeNoUpstream {
		t.Fatalf("no upstream: %+v", res)
	}
	plain := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	if res = ExecuteJobContext(ctx, plain.target(RoleReadWrite), pull); res.Code != CodeNotGit {
		t.Fatalf("plain folder: %+v", res)
	}
}

// A credential in the remote URL travels nowhere: not in the answer, not in
// the agent log (git's output is redacted), and the failure is git_failed.
func TestDotfilesExecPullCredentialURL(t *testing.T) {
	w, _ := gitDotWorld(t)
	const secret = "s3cr3tvalue"
	addr := refusedAddr(t) // refused at once (127.0.0.1:1 hangs in WSL)
	gitRun(t, w.repo, "remote", "set-url", "origin", "https://user:"+secret+"@"+addr+"/x.git")
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	writeAllowance(t, dir, CapDotfiles, time.Now())
	buf := &syncBuf{}
	a, err := NewAgent(b, &profile.Store{Dir: w.envmgr}, log.New(buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.BindingDir = &svc, false, dir
	h.set(func(h *fakeHub) { h.jobs = []string{`{"id":"%ID%","op":"dotfiles.pull"}`} })
	if err := a.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	raw := string(h.results[0])
	h.mu.Unlock()
	var res Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	hide := strings.NewReplacer(secret, "<credential>") // never in a failure message
	if res.OK || res.Code != CodeGitFailed {
		t.Fatalf("pull from an unreachable remote: %s", hide.Replace(raw))
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "127.0.0.1") {
		t.Fatalf("the answer carries the remote: %s", hide.Replace(raw))
	}
	if strings.Contains(buf.String(), secret) {
		t.Fatalf("the agent log carries the credential:\n%s", hide.Replace(buf.String()))
	}
	if !strings.Contains(buf.String(), "parent op=dotfiles.pull plan=- mode=- changed=0 failed=0 code=git_failed") {
		t.Fatalf("no job line:\n%s", hide.Replace(buf.String()))
	}
}

// The git log writer escapes and caps what it writes.
func TestGitLogWriter(t *testing.T) {
	buf := &syncBuf{}
	w := dotfilesLogFrom(withDotfilesLog(context.Background(), log.New(buf, "", 0))).(*gitLogWriter)
	fmt.Fprintf(w, "one\r\ntwo \x1b[31mred\n%s\npartial", strings.Repeat("x", 2000))
	w.flush()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 4 || lines[0] != "dotfiles git: one" || strings.ContainsRune(buf.String(), 0x1b) || lines[3] != "dotfiles git: partial" {
		t.Fatalf("lines %q", lines)
	}
	if len(lines[2]) > maxGitLogLineSize+len("dotfiles git: ")+16 {
		t.Fatalf("an uncapped line of %d bytes", len(lines[2]))
	}
	for i := 0; i < maxGitLogLines+50; i++ {
		fmt.Fprintln(w, "more")
	}
	if n := strings.Count(buf.String(), "\n"); n != maxGitLogLines+1 {
		t.Fatalf("%d lines logged", n)
	}
	if !strings.Contains(buf.String(), "more output not logged") {
		t.Fatal("no cap note")
	}
	if dotfilesLogFrom(context.Background()) == nil {
		t.Fatal("no writer without a logger")
	}
}
