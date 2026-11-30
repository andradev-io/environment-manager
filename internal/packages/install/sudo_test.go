package install

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

func TestSudoArgv(t *testing.T) {
	t.Run("root: no sudo", func(t *testing.T) {
		w := newWorld(t, asRoot(debian), []platform.ManagerInfo{aptInfo})
		w.m.known[key(pkgid.Apt, "jq")] = true
		p := w.prepare(names("jq"), Options{})
		if got := argvs(p); !slices.Equal(got, []string{"/usr/bin/apt-get install --no-remove -y -- jq"}) {
			t.Fatalf("steps %q", got)
		}
		st := p.Steps()[0]
		if st.Sudo || !st.Elevated || st.Marker != markerRoot || !strings.Contains(st.Line(), "(runs as root)") {
			t.Errorf("%+v", st)
		}
		w.run(p)
		s := w.m.attachs[0]
		if !strings.HasPrefix(s.Dir, "/tmp/envmgr-run-") {
			t.Errorf("root ran in %s", s.Dir)
		}
		if !slices.Equal(s.Env, []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color"}) {
			t.Errorf("root apt-get got %q", s.Env)
		}
	})
	t.Run("user, attended", func(t *testing.T) {
		w := debianWorld(t)
		got := argvs(w.prepare(names("jq"), Options{}))
		want := []string{"/usr/bin/sudo -v", "/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- jq", "/usr/bin/sudo -k"}
		if !slices.Equal(got, want) {
			t.Errorf("steps %q", got)
		}
	})
	t.Run("user, unattended", func(t *testing.T) {
		w := debianWorld(t)
		w.m.noPassword = true
		p := w.prepare(names("jq"), Options{Unattended: true})
		want := []string{"/usr/bin/sudo -n -- /usr/bin/apt-get install --no-remove -y -- jq", "/usr/bin/sudo -k"}
		if got := argvs(p); !slices.Equal(got, want) {
			t.Errorf("steps %q", got)
		}
		if !strings.Contains(w.m.eventLog(), "query sudo -n -l /usr/bin/apt-get install --no-remove -y -- jq") {
			t.Errorf("no sudo -n -l check:\n%s", w.m.eventLog())
		}
		rep := w.run(p)
		if itemOf(t, rep.Items, "jq").Outcome != Installed {
			t.Errorf("%+v", rep.Items)
		}
	})
	t.Run("unattended, sudo needs a password", func(t *testing.T) {
		w := debianWorld(t)
		p := w.prepare(names("jq"), Options{Unattended: true})
		if len(p.Steps()) != 0 {
			t.Fatalf("steps %q", argvs(p))
		}
		rep := w.run(p)
		it := itemOf(t, rep.Items, "jq")
		if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "password") || rep.ExitCode() != exitcode.NeedsPerson {
			t.Errorf("%+v exit %d", it, rep.ExitCode())
		}
		if len(w.m.attachs) != 0 {
			t.Errorf("ran %q", attached(w.m))
		}
	})
	t.Run("no sudo", func(t *testing.T) {
		w := debianWorld(t)
		w.host.Sudo = func() Sudo { return Sudo{Why: "sudo was not found"} }
		p := w.prepare(names("jq"), Options{})
		if len(p.Steps()) != 0 {
			t.Fatalf("steps %q", argvs(p))
		}
		it := itemOf(t, p.Items(), "jq")
		if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "sudo was not found") || !strings.Contains(it.Command, "apt-get install") {
			t.Errorf("%+v", it)
		}
	})
	t.Run("another sudo path is in the id", func(t *testing.T) {
		w := debianWorld(t)
		a := w.prepare(names("jq"), Options{PlanOnly: true}).ID()
		w.m.sudoPath = "/bin/sudo"
		b := w.prepare(names("jq"), Options{PlanOnly: true}).ID()
		if a == b || a == "" {
			t.Errorf("ids %s %s", a, b)
		}
	})
}

// sudo envmgr is refused before anything (root with SUDO_USER).
func TestSudoEnvmgrIsRefused(t *testing.T) {
	m := asRoot(debian)
	m.Privilege.SudoUser = "ana"
	w := newWorld(t, m, []platform.ManagerInfo{aptInfo})
	_, err := w.host.Prepare(context.Background(), w.svc, names("jq"), Options{})
	if !errors.Is(err, ErrSudoInvoked) || ErrorCode(err) != exitcode.Refused {
		t.Fatalf("err %v", err)
	}
	if len(w.m.queries) != 0 {
		t.Error("queries ran")
	}
}

// Only the fixed root manager paths are ever passed to sudo.
func TestSudoOnlyRunsFixedPaths(t *testing.T) {
	b := &builder{p: &Prepared{sudo: Sudo{Path: "/usr/bin/sudo", RootDir: "/"}}}
	for _, p := range []string{"/usr/bin/apt-get", "/usr/bin/dnf", "/usr/bin/pacman"} {
		if _, err := b.sudoArgv([]string{p, "install"}); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"/home/linuxbrew/.linuxbrew/bin/brew", "/usr/local/bin/apt-get", "/bin/sh", "/usr/bin/flatpak"} {
		if _, err := b.sudoArgv([]string{p, "install"}); err == nil {
			t.Errorf("%s accepted through sudo", p)
		}
	}
}

// aptBrewWorld plans jq with apt (elevated) and ripgrep with brew (not).
func aptBrewWorld(t *testing.T) (*world, Options) {
	w := debianWorld(t, brewLinux)
	return w, Options{}
}

func aptBrewRequest(w *world) packages.Request {
	return w.file("version: 1\ngroups:\n  g:\n    - jq\n    - git\n    - ripgrep: {via: brew}\n", "g")
}

// After sudo was used, sudo -k runs before any unelevated installer, so an
// installer that tries sudo -n finds no credential.
func TestTicketIsDroppedBeforeUnelevatedInstallers(t *testing.T) {
	w, o := aptBrewWorld(t)
	p := w.prepare(aptBrewRequest(w), o)
	want := []string{
		"/usr/bin/sudo -v",
		"/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- jq",
		"/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- git",
		"/usr/bin/sudo -k",
		"/home/linuxbrew/.linuxbrew/bin/brew install --formula ripgrep",
	}
	if got := argvs(p); !slices.Equal(got, want) {
		t.Fatalf("steps:\n%s", strings.Join(got, "\n"))
	}
	w.run(p)
	if !slices.Equal(w.m.unelevatedSaw, []bool{false}) {
		t.Errorf("an unelevated installer could have used sudo -n: %v", w.m.unelevatedSaw)
	}
}

// sudo -k runs on every way out once sudo was used.
func TestSudoDropOnEveryExit(t *testing.T) {
	cases := map[string]func(w *world, cancel context.CancelFunc){
		"success": func(*world, context.CancelFunc) {},
		"failure": func(w *world, _ context.CancelFunc) { w.m.installExit[key(pkgid.Apt, "jq")] = 100 },
		"manager stop": func(w *world, _ context.CancelFunc) {
			w.host.Runner = &startFails{fakeMachine: w.m, match: func(s proc.Spec) bool { return slices.Contains(s.Args, manager.AptPath) }}
		},
		"interrupt during an install": func(w *world, cancel context.CancelFunc) {
			w.m.onAttach = func(s proc.Spec) {
				if slices.Contains(s.Args, "jq") {
					cancel()
				}
			}
		},
		"interrupt at the sudo prompt": func(w *world, cancel context.CancelFunc) {
			w.m.validateExit = 1
			w.m.onAttach = func(s proc.Spec) {
				if slices.Equal(s.Args, []string{"-v"}) {
					cancel()
				}
			}
		},
		"sudo -v fails": func(w *world, _ context.CancelFunc) { w.m.validateExit = 1 },
		"a working folder cannot be made": func(w *world, _ context.CancelFunc) {
			inner := w.host.WorkDir
			w.host.WorkDir = func(e bool) (string, func(), error) {
				if len(w.m.attachs) > 0 {
					return "", nil, errors.New("disk full")
				}
				return inner(e)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			w, o := aptBrewWorld(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			setup(w, cancel)
			p, err := w.host.Prepare(context.Background(), w.svc, aptBrewRequest(w), o)
			if err != nil {
				t.Fatal(err)
			}
			rep := p.Run(ctx, Terminal{})
			ran := attached(w.m)
			if len(ran) == 0 || ran[len(ran)-1] != "/usr/bin/sudo -k" && !slices.Contains(ran, "/usr/bin/sudo -k") {
				t.Fatalf("no sudo -k:\n%s", strings.Join(ran, "\n"))
			}
			if w.m.ticket {
				t.Error("the ticket survived")
			}
			idx := slices.Index(ran, "/usr/bin/sudo -k")
			for _, a := range ran[:idx] {
				if strings.Contains(a, "brew") {
					t.Errorf("brew ran before sudo -k: %s", a)
				}
			}
			if strings.HasPrefix(name, "interrupt") {
				if !rep.Interrupted || rep.ExitCode() != exitcode.Interrupted {
					t.Errorf("interrupted %v exit %d", rep.Interrupted, rep.ExitCode())
				}
				if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != NotRun {
					t.Errorf("ripgrep %+v", it)
				}
				for _, a := range ran[idx+1:] {
					t.Errorf("started after the interrupt: %s", a)
				}
			}
		})
	}
}

// A failing sudo -k: nothing unelevated runs.
func TestFailingSudoDropBlocksUnelevated(t *testing.T) {
	w, o := aptBrewWorld(t)
	w.m.dropExit = 1
	rep := w.run(w.prepare(aptBrewRequest(w), o))
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != NotRun || !strings.Contains(it.Reason, "sudo -k failed") {
		t.Errorf("ripgrep %+v", it)
	}
	for _, a := range attached(w.m) {
		if strings.Contains(a, "brew") {
			t.Errorf("ran %s", a)
		}
	}
	if rep.ExitCode() != exitcode.NeedsPerson || len(rep.Warnings) == 0 {
		t.Errorf("exit %d warnings %q", rep.ExitCode(), rep.Warnings)
	}
}

// A wrong password three times: elevated entries need a person, the others
// continue, exit 3.
func TestSudoValidateFailure(t *testing.T) {
	w, o := aptBrewWorld(t)
	w.m.validateExit = 1
	rep := w.run(w.prepare(aptBrewRequest(w), o))
	for _, n := range []string{"jq", "git"} {
		if it := itemOf(t, rep.Items, n); it.Outcome != NeedsPerson {
			t.Errorf("%s %+v", n, it)
		}
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != Installed {
		t.Errorf("ripgrep %+v", it)
	}
	if rep.ExitCode() != exitcode.NeedsPerson {
		t.Errorf("exit %d", rep.ExitCode())
	}
}

// Ctrl-C during an install: the installer is waited for and verified, the
// rest is not run, exit 130.
func TestInterruptDuringAnInstall(t *testing.T) {
	for _, installs := range []bool{true, false} {
		w, o := aptBrewWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		w.m.noEffect[key(pkgid.Apt, "jq")] = !installs
		w.m.onAttach = func(s proc.Spec) {
			if slices.Contains(s.Args, "jq") {
				cancel()
			}
		}
		p := w.prepare(aptBrewRequest(w), o)
		rep := p.Run(ctx, Terminal{})
		cancel()
		jq := itemOf(t, rep.Items, "jq")
		if installs && jq.Outcome != Installed || !installs && jq.Outcome != Interrupted {
			t.Errorf("installs=%v: jq %+v", installs, jq)
		}
		if it := itemOf(t, rep.Items, "git"); it.Outcome != NotRun {
			t.Errorf("git %+v", it)
		}
		if rep.ExitCode() != exitcode.Interrupted || !rep.Interrupted {
			t.Errorf("exit %d", rep.ExitCode())
		}
	}
}

// A cancel during the queries of Prepare: an error that gives 130, and the
// lock is released.
func TestInterruptDuringPrepare(t *testing.T) {
	w := debianWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner := &cancelOnQuery{fakeMachine: w.m, cancel: cancel}
	w.host.Runner = runner
	_, err := w.host.Prepare(ctx, w.svc, names("jq", "ripgrep"), Options{})
	if ErrorCode(err) != exitcode.Interrupted {
		t.Fatalf("err %v", err)
	}
	w.host.Runner = w.m
	p, err := w.host.Prepare(context.Background(), w.svc, names("jq"), Options{})
	if err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
	p.Close()
}

type cancelOnQuery struct {
	*fakeMachine
	cancel context.CancelFunc
}

func (c *cancelOnQuery) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	c.cancel()
	return c.fakeMachine.Query(ctx, s, limit)
}

// Terminal.Hold is held around every program started on the terminal.
func TestHoldAroundEveryAttach(t *testing.T) {
	w, o := aptBrewWorld(t)
	var mu sync.Mutex
	held := 0
	var reasons []string
	w.m.onAttach = func(s proc.Spec) {
		mu.Lock()
		defer mu.Unlock()
		if held != 1 {
			t.Errorf("%s %q ran with %d holds", s.Path, s.Args, held)
		}
	}
	term := Terminal{Hold: func(reason string) func() {
		mu.Lock()
		held++
		reasons = append(reasons, reason)
		mu.Unlock()
		return func() { mu.Lock(); held--; mu.Unlock() }
	}}
	w.run2(w.prepare(aptBrewRequest(w), o), term)
	if held != 0 || len(reasons) != len(w.m.attachs) {
		t.Errorf("held %d, %d holds for %d programs", held, len(reasons), len(w.m.attachs))
	}
}
