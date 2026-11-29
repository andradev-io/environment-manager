//go:build envmgr_preflightprobe

package steps

// This file runs only in the test build with -tags envmgr_preflightprobe, in
// which apt's exact-name check counts as proven (a release build never runs
// apt, so no wizard preview there has a sudo step). It checks the real
// preview and run of a plan with sudo -v and sudo -k, on fake programs only.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/andradev-io/environment-manager/internal/setup"
)

var (
	debianMachine = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "debian", VersionID: "13"}}
	aptManager    = platform.ManagerInfo{Manager: pkgid.Apt, Path: manager.AptPath, Usable: true}
	brewOnLinux   = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/home/linuxbrew/.linuxbrew/bin/brew", Usable: true}
)

// playAptAndSudo makes w's fake machine answer dpkg-query, apt-cache and sudo
// (NOPASSWD when noPassword).
func playAptAndSudo(w *pkgWorld, noPassword bool) {
	apt := map[string]bool{}
	w.pm.query = func(s proc.Spec) (proc.Result, bool) {
		a := s.Args
		last := a[len(a)-1]
		switch {
		case s.Path == manager.DpkgQueryPath:
			if apt[last] {
				return proc.Result{Stdout: []byte(last + " installed\n")}, true
			}
			if s.Stderr != nil {
				fmt.Fprintf(s.Stderr, "dpkg-query: no packages found matching %s\n", last)
			}
			return proc.Result{ExitCode: 1}, true
		case s.Path == manager.AptCachePath:
			return proc.Result{Stdout: []byte(last + "\n")}, true
		case s.Path == "/usr/bin/sudo" && len(a) > 2 && a[0] == "-n" && a[1] == "-l":
			if noPassword {
				return proc.Result{}, true
			}
			return proc.Result{ExitCode: 1}, true
		}
		return proc.Result{}, false
	}
	w.pm.attach = func(s proc.Spec) (int, bool) {
		if s.Path != "/usr/bin/sudo" {
			return 0, false
		}
		a := s.Args
		if len(a) == 1 {
			return 0, true // -v, -k
		}
		apt[a[len(a)-1]] = true
		return 0, true
	}
}

const debianFile = "version: 1\ngroups:\n  base:\n    - jq\n    - ripgrep: {via: brew}\n"

func TestPackagesSudoPreviewAndRun(t *testing.T) {
	w := newPkgWorld(t, debianMachine, aptManager, brewOnLinux)
	w.homeFile(debianFile)
	playAptAndSudo(w, false)
	env := w.env(attendedRun, "base")
	op, err := w.step.Prepare(context.Background(), env, w.detect(env), failAsker{t})
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	acts := op.Preview()
	want := []string{
		"/usr/bin/sudo -v",
		"/usr/bin/sudo -- /usr/bin/apt-get install",
		"/usr/bin/sudo -k",
		"/home/linuxbrew/.linuxbrew/bin/brew install --formula ripgrep",
	}
	if len(acts) != len(want) {
		t.Fatalf("preview %+v", acts)
	}
	for i, a := range acts {
		if !strings.HasPrefix(strings.Join(a.Runs, " "), want[i]) {
			t.Errorf("action %d runs %q, want %q...", i, a.Runs, want[i])
		}
		if a.Elevated != (i < 3) || a.NeedsElevation != (i < 3) {
			t.Errorf("action %d elevated %v needs %v", i, a.Elevated, a.NeedsElevation)
		}
	}
	op.(setup.Closer).Close()

	r := w.run(w.env(attendedRun, "base"), "y\n", nil)
	r.want(t, setup.Done, 0)
	got := strings.Join(w.pm.attaches, "\n")
	order := []string{"/usr/bin/sudo -v", "apt-get install", "/usr/bin/sudo -k", "brew install"}
	at := 0
	for _, o := range order {
		i := strings.Index(got[at:], o)
		if i < 0 {
			t.Fatalf("%q not after position %d in:\n%s", o, at, got)
		}
		at += i + len(o)
	}

	// --yes: no sudo -v; sudo -n; sudo -k still drops the ticket.
	w2 := newPkgWorld(t, debianMachine, aptManager, brewOnLinux)
	w2.homeFile(debianFile)
	playAptAndSudo(w2, true)
	r = w2.run(w2.env(yesRun, "base"), "", nil)
	r.want(t, setup.Done, 0)
	got = strings.Join(w2.pm.attaches, "\n")
	if strings.Contains(got, "sudo -v") || !strings.Contains(got, "/usr/bin/sudo -n -- /usr/bin/apt-get") || !strings.Contains(got, "/usr/bin/sudo -k") {
		t.Errorf("unattended sudo:\n%s", got)
	}
}
