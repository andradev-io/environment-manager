package remote

// Gate E7, package eb (L-eb5): every answer the child's executor really
// gives is one the hub's check (checkDotfilesAnswer) takes unchanged: each
// op's success, a stopped link, a plan_changed link and each refusal a setup
// on this machine can produce.

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// okAnswer stands for a successful answer in answerCheck.run.
const okAnswer = "ok"

// answerCheck runs jobs on the executor and checks each answer against the
// hub's check for its job, noting the codes seen.
type answerCheck struct {
	t    *testing.T
	seen map[string]bool
}

// run executes job on tg under ctx and fails the test unless the answer is
// want (okAnswer: success; "": a failure without a code; else that code) and
// checkDotfilesAnswer takes it unchanged.
func (c *answerCheck) run(name string, ctx context.Context, tg Target, job Job, want string) Result {
	c.t.Helper()
	res := ExecuteJobContext(ctx, tg, job)
	if want == okAnswer && !res.OK || want != okAnswer && (res.OK || res.Code != want) {
		c.t.Fatalf("%s (%s): want %q, got %+v", name, job.Op, want, res)
	}
	out, err := checkDotfilesAnswer(job, res)
	if err != nil {
		c.t.Fatalf("%s (%s): the hub refuses the answer: %v", name, job.Op, err)
	}
	if out.OK != res.OK || out.Code != res.Code || !reflect.DeepEqual(out.Dotfiles, res.Dotfiles) {
		c.t.Fatalf("%s (%s): the hub changed the answer %+v into %+v", name, job.Op, res, out)
	}
	c.seen[want] = true
	return res
}

func (c *answerCheck) plan(tg Target, copyMode bool) string {
	c.t.Helper()
	return c.run("plan", context.Background(), tg, Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: copyMode}}, okAnswer).Dotfiles.PlanID
}

func linkJob(id string, copyMode bool) Job {
	return Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: id, Copy: copyMode}}
}

func hasOpSuffix(d *DotfilesResult, suffix string) bool {
	for _, e := range d.Entries {
		if strings.HasSuffix(e.Op, suffix) {
			return true
		}
	}
	return false
}

func TestExecutorAnswersPassHubCheck(t *testing.T) {
	c := &answerCheck{t: t, seen: map[string]bool{}}
	bg := context.Background()
	status, pull := Job{Op: OpDotfilesStatus}, Job{Op: OpDotfilesPull}
	unlink, dryUnlink := Job{Op: OpDotfilesUnlink}, Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}

	// A plain folder: each op, a link that moves a file aside (copies stay
	// on unlink), and where symlinks can be made a symlink link whose
	// unlink restores the file it moved aside.
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
	w.approveAll(t)
	writeTestFile(t, filepath.Join(w.home, ".zshrc"), "mine\n")
	tg := w.target(RoleReadWrite)
	c.run("status", bg, tg, status, okAnswer)
	c.plan(tg, false)
	c.run("copy link", bg, tg, linkJob(c.plan(tg, true), true), okAnswer)
	c.run("status after the link", bg, tg, status, okAnswer)
	c.run("dry unlink of copies", bg, tg, dryUnlink, okAnswer)
	c.run("unlink of copies", bg, tg, unlink, okAnswer)
	c.run("unlink with nothing recorded", bg, tg, unlink, okAnswer)
	for _, name := range []string{".zshrc", ".second"} {
		if err := os.Remove(filepath.Join(w.home, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(w.home, ".zshrc"), "mine\n")
	if d := t.TempDir(); os.Symlink(filepath.Join(d, "x"), filepath.Join(d, "l")) == nil {
		// A world of its own: in w the copies' records stay (an unlink keeps
		// copies), so a link there leaves ~/.zshrc to its copy record and
		// moves nothing aside, and the unlink would have nothing to restore.
		sw := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
		sw.approveAll(t)
		writeTestFile(t, filepath.Join(sw.home, ".zshrc"), "mine\n")
		stg := sw.target(RoleReadWrite)
		c.run("symlink link", bg, stg, linkJob(c.plan(stg, false), false), okAnswer)
		if res := c.run("dry unlink", bg, stg, dryUnlink, okAnswer); !hasOpSuffix(res.Dotfiles, "+would-restore") {
			t.Fatalf("dry unlink: %+v", res.Dotfiles.Entries)
		}
		if res := c.run("unlink", bg, stg, unlink, okAnswer); !hasOpSuffix(res.Dotfiles, "+restored") {
			t.Fatalf("unlink: %+v", res.Dotfiles.Entries)
		}
		if got := readTestFile(t, filepath.Join(sw.home, ".zshrc")); got != "mine\n" {
			t.Fatalf("the unlink restored %q", got)
		}
	} else {
		t.Log("symlinks cannot be made here: the symlink link and the unlink that restores are not run")
	}

	// plan_changed: a destination appeared after the plan
	id := c.plan(tg, true)
	writeTestFile(t, filepath.Join(w.home, ".second"), "theirs\n")
	if res := c.run("link of a changed plan", bg, tg, linkJob(id, true), CodePlanChanged); res.Dotfiles.PlanID == id {
		t.Fatal("plan_changed names the old plan")
	}
	if err := os.Remove(filepath.Join(w.home, ".second")); err != nil {
		t.Fatal(err)
	}

	// stopped: the run's context ends while the first of two missing
	// entries is placed (the two dry runs of two entries each ask for the
	// time first)
	s := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
	s.approveAll(t)
	stg := s.target(RoleReadWrite)
	id = c.plan(stg, true)
	ctx, cancel := context.WithCancel(bg)
	calls := 0
	svc := s.svc
	svc.Now = func() time.Time {
		if calls++; calls == 5 {
			cancel()
		}
		return time.Now()
	}
	stg.Dotfiles = &svc
	if res := c.run("stopped link", ctx, stg, linkJob(id, true), CodeStopped); res.Dotfiles == nil || len(res.Dotfiles.Entries) != 1 {
		t.Fatalf("stopped link: %+v", res.Dotfiles)
	}
	cancel()
	c.run("unlink after the stopped link", bg, s.target(RoleReadWrite), unlink, okAnswer)

	// The refusals before the service.
	jobs := []Job{status, {Op: OpDotfilesPlan}, pull, linkJob(testPlanID, true), unlink, dryUnlink}
	for _, j := range jobs {
		no := w.target(RoleReadWrite)
		no.Allowance = func(string) (bool, error) { return false, nil }
		c.run("not allowed", bg, no, j, CodeNotGranted)
		no.Allowance = nil
		c.run("no allowance check", bg, no, j, CodeNotGranted)
		unreadable := w.target(RoleReadWrite)
		unreadable.Allowance = func(string) (bool, error) { return false, fmt.Errorf("parent.json: unexpected end of JSON input") }
		c.run("unreadable allowance", bg, unreadable, j, CodeLocked)
		priv := w.target(RoleReadWrite)
		priv.Privileged = true
		c.run("privileged", bg, priv, j, CodePrivileged)
		ro := w.target(RoleReadOnly)
		if j.Mutates() {
			c.run("read-only", bg, ro, j, CodeReadOnly)
		}
		bare := Target{Role: RoleReadWrite, Allowance: func(string) (bool, error) { return true, nil }}
		c.run("no envmgr home", bg, bare, j, "")
	}
	c.run("read-only status", bg, w.target(RoleReadOnly), status, okAnswer)

	// the dotfiles lock held by `envmgr dotfiles` on the machine
	unlock, err := w.svc.Store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	c.run("link under a held lock", bg, tg, linkJob(c.plan(tg, true), true), CodeLocked)
	c.run("pull under a held lock", bg, tg, pull, CodeLocked)
	unlock()
	c.run("not a git work tree", bg, tg, pull, CodeNotGit)
	c.run("link after the lock", bg, tg, linkJob(c.plan(tg, true), true), okAnswer)
	if unlock, err = w.svc.Store.Lock(); err != nil {
		t.Fatal(err)
	}
	c.run("unlink under a held lock", bg, tg, unlink, CodeLocked)
	unlock()
	c.run("unlink after the lock", bg, tg, unlink, okAnswer)

	// a broken manifest
	manifest := filepath.Join(w.repo, dotfiles.ManifestFile)
	good := readTestFile(t, manifest)
	writeTestFile(t, manifest, `{"links": [ {"src": ".zshrc"`)
	for _, j := range []Job{status, {Op: OpDotfilesPlan}, linkJob(testPlanID, true)} {
		c.run("broken manifest", bg, tg, j, CodeManifestInvalid)
	}
	writeTestFile(t, manifest, good)

	// a registered folder that breaks a safety rule
	if err := w.svc.Store.SaveConfig(dotfiles.Config{Dir: w.home}); err != nil {
		t.Fatal(err)
	}
	for _, j := range []Job{status, {Op: OpDotfilesPlan}, pull, linkJob(testPlanID, true)} {
		c.run("refused folder", bg, tg, j, CodeRepoRefused)
	}
	c.run("unlink with a refused folder", bg, tg, unlink, okAnswer)

	// no repository registered
	e := emptyDotWorld(t)
	etg := e.target(RoleReadWrite)
	for _, j := range []Job{status, {Op: OpDotfilesPlan}, pull, linkJob(testPlanID, true)} {
		c.run("no repository", bg, etg, j, CodeNoRepository)
	}
	if res := c.run("unlink with no repository", bg, etg, unlink, okAnswer); res.Dotfiles.Registered {
		t.Fatalf("unlink with no repository: %+v", res.Dotfiles)
	}

	// over the limits: a manifest of 501 entries, a record of 501 links
	var links []string
	for i := 0; i < dotfilesMaxEntries+1; i++ {
		links = append(links, fmt.Sprintf(`{"src": ".zshrc", "dest": "~/many/f%03d"}`, i))
	}
	big := newDotWorld(t, strings.Join(links, ","))
	btg := big.target(RoleReadWrite)
	for _, j := range []Job{status, {Op: OpDotfilesPlan}, linkJob(testPlanID, true)} {
		c.run("501 entries", bg, btg, j, CodePlanTooLarge)
	}
	var rec dotfiles.Applied
	for i := 0; i < dotfilesMaxEntries+1; i++ {
		rec.Links = append(rec.Links, dotfiles.AppliedLink{Src: filepath.Join(big.repo, ".zshrc"), Dest: filepath.Join(big.home, fmt.Sprintf("r%03d", i)), Mode: "link"})
	}
	if err := big.svc.Store.SaveApplied(rec); err != nil {
		t.Fatal(err)
	}
	c.run("501 records", bg, btg, unlink, CodePlanTooLarge)
	c.run("501 records, dry", bg, btg, dryUnlink, CodePlanTooLarge)

	// A clone: status, plan and pull, and the pull's refusals.
	g, upstream := gitDotWorld(t)
	gtg := g.target(RoleReadWrite)
	if res := c.run("status of a clone", bg, gtg, status, okAnswer); res.Dotfiles.Repo == nil || !res.Dotfiles.Repo.Git {
		t.Fatalf("status of a clone: %+v", res.Dotfiles.Repo)
	}
	c.plan(gtg, true)
	writeTestFile(t, filepath.Join(upstream, ".zshrc"), "# zsh v2\n")
	gitRun(t, upstream, "commit", "-qam", "two")
	if res := c.run("pull", bg, gtg, pull, okAnswer); res.Dotfiles.Pulled.From == res.Dotfiles.Pulled.To {
		t.Fatalf("pull: %+v", res.Dotfiles.Pulled)
	}
	c.run("pull, up to date", bg, gtg, pull, okAnswer)
	if unlock, err = g.svc.Store.Lock(); err != nil {
		t.Fatal(err)
	}
	c.run("pull under a held lock", bg, gtg, pull, CodeLocked)
	unlock()

	gm := filepath.Join(g.repo, dotfiles.ManifestFile)
	writeTestFile(t, gm, `{"links": []}`)
	c.run("pull with local changes", bg, gtg, pull, CodeRepoDirty)
	gitRun(t, g.repo, "checkout", "--", dotfiles.ManifestFile)

	gitRun(t, g.repo, "branch", "--unset-upstream")
	c.run("pull without upstream", bg, gtg, pull, CodeNoUpstream)
	gitRun(t, g.repo, "branch", "--set-upstream-to=origin/main")

	gitRun(t, g.repo, "remote", "set-url", "origin", "ext::false")
	c.run("pull from a remote helper", bg, gtg, pull, CodeRemoteRefused)
	gitRun(t, g.repo, "remote", "set-url", "origin", "https://"+refusedAddr(t)+"/x.git")
	c.run("pull from an unreachable remote", bg, gtg, pull, CodeGitFailed)
	gitRun(t, g.repo, "remote", "set-url", "origin", upstream)

	hook := filepath.Join(g.envmgr, dotfiles.NoHooksDir, "post-merge")
	writeTestFile(t, hook, "#!/bin/sh\n")
	c.run("pull with a hook in the empty hooks folder", bg, gtg, pull, CodeHooksDirNotEmpty)
	c.run("status with a hook in the empty hooks folder", bg, gtg, status, okAnswer)
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	c.run("pull after the hook", bg, gtg, pull, okAnswer)

	t.Setenv("PATH", "")
	c.run("pull without git", bg, gtg, pull, CodeGitMissing)
	if res := c.run("status without git", bg, gtg, status, okAnswer); res.Dotfiles.Repo != nil {
		t.Fatalf("status without git: %+v", res.Dotfiles.Repo)
	}

	// Every code this child can produce was seen (git_timeout has its own
	// test; unknown_operation comes from an older child only).
	for _, code := range dotfilesCodes {
		if code != CodeGitTimeout && code != CodeUnknownOperation && !c.seen[code] {
			t.Errorf("no answer with %s", code)
		}
	}
}

// refusedAddr is a loopback address that refuses a connection at once on
// every system the tests run on: a port that was just listened on and closed.
// A fixed low port is not enough: in WSL a connect to 127.0.0.1:1 is neither
// refused nor answered, so git would wait for the pull's deadline.
func refusedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// hangingServer accepts connections and never answers; it returns its
// address.
func hangingServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}

// A pull whose git outlasts the pull's deadline answers git_timeout, which
// the hub takes unchanged.
func TestExecutorGitTimeoutPassesHubCheck(t *testing.T) {
	g, _ := gitDotWorld(t)
	prev := dotfilesTimings[OpDotfilesPull]
	tm := prev
	tm.child = 2 * time.Second
	dotfilesTimings[OpDotfilesPull] = tm
	t.Cleanup(func() { dotfilesTimings[OpDotfilesPull] = prev })
	gitRun(t, g.repo, "remote", "set-url", "origin", "https://"+hangingServer(t)+"/x.git")
	c := &answerCheck{t: t, seen: map[string]bool{}}
	start := time.Now()
	c.run("pull from a remote that never answers", context.Background(), g.target(RoleReadWrite), Job{Op: OpDotfilesPull}, CodeGitTimeout)
	t.Logf("answered after %v", time.Since(start).Round(100*time.Millisecond))
}
