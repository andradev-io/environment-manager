package gopassinstall_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/gopassinstall"
	gt "github.com/andradev-io/environment-manager/internal/packages/gopassinstall/gopasstest"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

func opts(w *gt.World, o gopassinstall.Options) gopassinstall.Options {
	o.Host, o.Status = w.Host, w.Status
	return o
}

func prepare(t *testing.T, w *gt.World, o gopassinstall.Options) *gopassinstall.Result {
	t.Helper()
	r, err := gopassinstall.PrepareDetailed(context.Background(), w.Service, opts(w, o))
	if err != nil {
		t.Fatalf("PrepareDetailed: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func item(t *testing.T, items []install.Item, name string) install.Item {
	t.Helper()
	for _, it := range items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("no item %s in %+v", name, items)
	return install.Item{}
}

func hasItem(items []install.Item, name string) bool {
	for _, it := range items {
		if it.Name == name {
			return true
		}
	}
	return false
}

func stepFor(r *gopassinstall.Result, name string) (install.Step, bool) {
	for _, s := range r.Prepared.Steps() {
		if s.Kind == install.StepInstall && s.Entry.Name == name {
			return s, true
		}
	}
	return install.Step{}, false
}

func joined(lines []string) string { return strings.Join(lines, "\n") }

// Debian family without nix or brew and without sudo: no install command,
// gopass's own setup text shown, git left to a person (apt needs root), exit
// 3, no installer started, and the only query is apt's presence query for
// git: gopass and gnupg are never asked of any manager.
func TestDebianFamilyIsManual(t *testing.T) {
	for _, name := range []string{"debian-13", "ubuntu-26.04", "mint-22", "pop-24.04", "wsl2-ubuntu"} {
		t.Run(name, func(t *testing.T) {
			fx := gt.Machine(t, name)
			// Only the family's own managers: brew and nix are taken out (some
			// fixtures have them; TestDebianUsesBrewOrNixFirst covers that).
			fx = fx.Without(pkgid.Brew, pkgid.Nix)
			w := gt.NewWorld(t, fx)
			r := prepare(t, w, gopassinstall.Options{})
			if len(r.Prepared.Steps()) != 0 || r.Prepared.Runnable() {
				t.Fatalf("steps %+v", r.Prepared.Steps())
			}
			gp := item(t, r.Prepared.Items(), "gopass")
			if gp.Outcome != install.NeedsPerson || !strings.Contains(gp.Reason, gopassinstall.SetupDocs) {
				t.Errorf("gopass %+v", gp)
			}
			if gp.Manager == pkgid.Apt {
				t.Error("gopass with apt")
			}
			man := joined(r.Manual)
			for _, want := range []string{"packages.gopass.pw", "gopass-archive-keyring", ".deb", gopassinstall.SetupDocs, "never installs gopass with apt"} {
				if !strings.Contains(man, want) {
					t.Errorf("manual text lacks %q:\n%s", want, man)
				}
			}
			if !strings.Contains(joined(r.Lines()), "packages.gopass.pw") {
				t.Error("Lines lack the setup text")
			}
			rep := r.Run(context.Background(), install.Terminal{})
			if rep.ExitCode() != 3 {
				t.Errorf("exit %d", rep.ExitCode())
			}
			if a := w.Runner.Attached(); len(a) != 0 {
				t.Errorf("ran %v", a)
			}
			// gopass and gnupg are never asked of any manager here. git is
			// apt's (its exact-name check is proven): only its presence is
			// asked; without sudo neither the preflight nor an install runs.
			if q := w.Runner.QueriesAbout("gopass", "gnupg"); len(q) != 0 {
				t.Errorf("queried %v", q)
			}
			for _, q := range w.Runner.Queries() {
				if !strings.HasPrefix(q, manager.DpkgQueryPath+" ") || !strings.HasSuffix(q, " -- git") {
					t.Errorf("queried %s", q)
				}
			}
			if git := item(t, rep.Items, "git"); git.Manager != pkgid.Apt || git.Outcome != install.NeedsPerson || !strings.Contains(git.Reason, "root") {
				t.Errorf("git %+v", git)
			}
			if after := r.After(context.Background(), rep); after.Checked {
				t.Error("checked gopass after installing nothing")
			}
		})
	}
}

// With sudo available (apt's exact-name check is proven), gopass is still
// never asked of apt or planned with it on the Debian family; only git may be
// an apt step.
func TestDebianFamilyNeverAptWithSudo(t *testing.T) {
	for _, name := range []string{"debian-13", "ubuntu-26.04", "mint-22", "pop-24.04", "wsl2-ubuntu"} {
		t.Run(name, func(t *testing.T) {
			w := gt.NewWorld(t, gt.Machine(t, name).Without(pkgid.Brew, pkgid.Nix))
			w.Host.Sudo = func() install.Sudo { return install.Sudo{Path: "/usr/bin/sudo", RootDir: "/"} }
			for _, unattended := range []bool{false, true} {
				r := prepare(t, w, gopassinstall.Options{Install: install.Options{Unattended: unattended, PlanOnly: true}})
				if _, ok := stepFor(r, "gopass"); ok {
					t.Errorf("gopass has a step: %+v", r.Prepared.Steps())
				}
				for _, s := range r.Prepared.Steps() {
					if s.Kind == install.StepInstall && s.Entry.Name != "git" {
						t.Errorf("step %+v", s)
					}
				}
				if it := item(t, r.Prepared.Items(), "gopass"); it.Outcome != install.NeedsPerson || it.Manager == pkgid.Apt {
					t.Errorf("gopass %+v", it)
				}
				if !strings.Contains(joined(r.Manual), "packages.gopass.pw") {
					t.Error("no setup text")
				}
				_ = r.Close()
			}
			if q := w.Runner.QueriesAbout("gopass"); len(q) != 0 {
				t.Errorf("queried %v", q)
			}
		})
	}
}

// Debian family with sudo, run: git is installed with apt through sudo,
// gopass stays manual with its setup text, exit 3. Without package lists (a
// fresh container: apt's exact-name check does not find git) nothing at all
// is installed, git fails and gopass is still manual: exit 1. gopass is never
// asked of apt in either case.
func TestDebianFamilyRunInstallsOnlyGit(t *testing.T) {
	for _, name := range []string{"debian-13", "ubuntu-26.04"} {
		t.Run(name, func(t *testing.T) {
			w := gt.NewWorld(t, gt.Machine(t, name).Without(pkgid.Brew, pkgid.Nix))
			w.Host.Sudo = func() install.Sudo { return install.Sudo{Path: "/usr/bin/sudo", RootDir: "/"} }
			r := prepare(t, w, gopassinstall.Options{})
			if !strings.Contains(joined(r.Lines()), "packages.gopass.pw") {
				t.Error("Lines lack the setup text")
			}
			rep := r.Run(context.Background(), install.Terminal{})
			want := []string{
				"/usr/bin/sudo -v",
				"/usr/bin/sudo -- " + manager.AptPath + " install --no-remove -y -- git",
				"/usr/bin/sudo -k",
			}
			if got := w.Runner.Attached(); !slices.Equal(got, want) {
				t.Errorf("ran %q, want %q", got, want)
			}
			if git := item(t, rep.Items, "git"); git.Outcome != install.Installed || git.Manager != pkgid.Apt {
				t.Errorf("git %+v", git)
			}
			if gp := item(t, rep.Items, "gopass"); gp.Outcome != install.NeedsPerson || gp.Manager == pkgid.Apt {
				t.Errorf("gopass %+v", gp)
			}
			if rep.ExitCode() != 3 {
				t.Errorf("exit %d", rep.ExitCode())
			}
			if q := w.Runner.QueriesAbout("gopass"); len(q) != 0 {
				t.Errorf("queried %v", q)
			}
			// git was installed, so gopass is checked again; nothing says
			// gopass was installed.
			if after := r.After(context.Background(), rep); after.NewTerminal || strings.Contains(joined(after.Lines), "gopass was installed") {
				t.Errorf("after %+v", after)
			}

			// No package lists: apt-cache does not list git exactly.
			w2 := gt.NewWorld(t, gt.Machine(t, name).Without(pkgid.Brew, pkgid.Nix))
			w2.Host.Sudo = w.Host.Sudo
			w2.Runner.NotInRepos[gt.Key(pkgid.Apt, "git")] = true
			r2 := prepare(t, w2, gopassinstall.Options{})
			if r2.Prepared.Runnable() {
				t.Errorf("runnable without package lists: %+v", r2.Prepared.Steps())
			}
			rep2 := r2.Run(context.Background(), install.Terminal{})
			if a := w2.Runner.Attached(); len(a) != 0 {
				t.Errorf("ran %v without package lists", a)
			}
			if git := item(t, rep2.Items, "git"); git.Outcome != install.Failed || !strings.Contains(git.Reason, "no such package") {
				t.Errorf("git %+v", git)
			}
			if gp := item(t, rep2.Items, "gopass"); gp.Outcome != install.NeedsPerson {
				t.Errorf("gopass %+v", gp)
			}
			if rep2.ExitCode() != 1 {
				t.Errorf("exit %d without package lists", rep2.ExitCode())
			}
			if q := w2.Runner.QueriesAbout("gopass"); len(q) != 0 {
				t.Errorf("queried %v", q)
			}
		})
	}
}

// Debian with brew or nix: gopass comes from it, never apt, and no setup
// text is added.
func TestDebianUsesBrewOrNixFirst(t *testing.T) {
	for _, extra := range []struct {
		mgr pkgid.Manager
		add func(gt.Fixture) gt.Fixture
	}{
		{pkgid.Brew, func(f gt.Fixture) gt.Fixture { return f.With(gt.BrewLinux) }},
		{pkgid.Nix, func(f gt.Fixture) gt.Fixture { return f.With(gt.NixLinux) }},
	} {
		t.Run(string(extra.mgr), func(t *testing.T) {
			w := gt.NewWorld(t, extra.add(gt.Machine(t, "ubuntu-26.04")))
			r := prepare(t, w, gopassinstall.Options{})
			s, ok := stepFor(r, "gopass")
			if !ok || s.Entry.Manager != extra.mgr {
				t.Fatalf("gopass step %+v %v; items %+v", s, ok, r.Prepared.Items())
			}
			if strings.Contains(joined(r.Manual), "packages.gopass.pw") {
				t.Error("setup text shown although gopass installs")
			}
			rep := r.Run(context.Background(), install.Terminal{})
			if it := item(t, rep.Items, "gopass"); it.Outcome != install.Installed {
				t.Errorf("gopass %+v", it)
			}
			for _, a := range w.Runner.Attached() {
				if strings.Contains(a, "apt") {
					t.Errorf("ran %s", a)
				}
			}
		})
	}
}

// An unrelated gopass on PATH is not counted as installed.
func TestUnrelatedGopassIsNotCounted(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "debian-13").With(gt.BrewLinux))
	w.Bins["/usr/bin/gopass"] = true
	w.Before = secretcheck.StoreStatus{State: secretcheck.UnknownVersion, Executable: "/usr/bin/gopass"}
	still := secretcheck.StoreStatus{State: secretcheck.UnknownVersion, Executable: "/usr/bin/gopass"}
	w.AfterStatus = &still
	r := prepare(t, w, gopassinstall.Options{})
	if s, ok := stepFor(r, "gopass"); !ok || s.Entry.Manager != pkgid.Brew {
		t.Fatalf("gopass not planned with brew: %+v", r.Prepared.Items())
	}
	if !strings.Contains(joined(r.Notes), "/usr/bin/gopass is not counted") {
		t.Errorf("notes %q", r.Notes)
	}
	rep := r.Run(context.Background(), install.Terminal{})
	after := r.After(context.Background(), rep)
	if !after.Checked || !strings.Contains(joined(after.Lines), "is not gopass") || !strings.Contains(joined(after.Lines), "brew") {
		t.Errorf("after %+v", after)
	}

	// Without brew or nix: manual, not present.
	w2 := gt.NewWorld(t, gt.Machine(t, "debian-13"))
	w2.Bins["/usr/bin/gopass"] = true
	w2.Before = w.Before
	r2 := prepare(t, w2, gopassinstall.Options{})
	if it := item(t, r2.Prepared.Items(), "gopass"); it.Outcome != install.NeedsPerson {
		t.Errorf("gopass %+v", it)
	}
	// Control: a real gopass at the same place is present.
	w3 := gt.NewWorld(t, gt.Machine(t, "debian-13"))
	w3.Bins["/usr/bin/gopass"] = true
	w3.Before = secretcheck.StoreStatus{State: secretcheck.NoStore, Executable: "/usr/bin/gopass", Version: "1.17.4"}
	r3 := prepare(t, w3, gopassinstall.Options{})
	if it := item(t, r3.Prepared.Items(), "gopass"); it.Outcome != install.Already {
		t.Errorf("real gopass %+v", it)
	}
}

// Fedora: dnf; Arch: pacman. Their exact-name check is proven: gopass is a
// sudo step of that manager's fixed path, checked by the preflight first, and
// the run installs it. A name the preflight does not find gets no step and
// starts no install of it.
func TestFedoraAndArch(t *testing.T) {
	for name, mgr := range map[string]pkgid.Manager{"fedora-43": pkgid.Dnf, "arch": pkgid.Pacman} {
		t.Run(name, func(t *testing.T) {
			sudo := func() install.Sudo { return install.Sudo{Path: "/usr/bin/sudo", RootDir: "/"} }
			w := gt.NewWorld(t, gt.Machine(t, name))
			w.Host.Sudo = sudo
			r := prepare(t, w, gopassinstall.Options{})
			s, ok := stepFor(r, "gopass")
			if !ok || s.Entry.Manager != mgr || !s.Sudo || s.Argv[0] != "/usr/bin/sudo" || s.Argv[len(s.Argv)-1] != "gopass" {
				t.Fatalf("gopass step %+v; items %+v", s, r.Prepared.Items())
			}
			if !slices.ContainsFunc(w.Runner.QueriesAbout("gopass"), func(q string) bool {
				return strings.Contains(q, " -Si ") || strings.Contains(q, " repoquery ")
			}) {
				t.Errorf("gopass's exact name was not checked: %v", w.Runner.Queries())
			}
			rep := r.Run(context.Background(), install.Terminal{})
			if gp := item(t, rep.Items, "gopass"); gp.Outcome != install.Installed || gp.Manager != mgr {
				t.Errorf("gopass %+v", gp)
			}

			// The preflight does not find gopass: no step, no install of it.
			w2 := gt.NewWorld(t, gt.Machine(t, name))
			w2.Host.Sudo = sudo
			w2.Runner.NotInRepos[gt.Key(mgr, "gopass")] = true
			r2 := prepare(t, w2, gopassinstall.Options{})
			if s, ok := stepFor(r2, "gopass"); ok {
				t.Errorf("gopass has a step although %s does not know it: %+v", mgr, s)
			}
			if gp := item(t, r2.Prepared.Items(), "gopass"); gp.Outcome != install.Failed || !strings.Contains(gp.Reason, "no such package") {
				t.Errorf("gopass %+v", gp)
			}
			rep2 := r2.Run(context.Background(), install.Terminal{})
			for _, a := range w2.Runner.Attached() {
				if strings.HasSuffix(a, " gopass") {
					t.Errorf("ran %s", a)
				}
			}
			if rep2.ExitCode() != 1 {
				t.Errorf("exit %d", rep2.ExitCode())
			}
		})
	}
}

// RHEL: never dnf; nix when present, else manual.
func TestRHELNeverDnf(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "rhel-9"))
	r := prepare(t, w, gopassinstall.Options{})
	gp := item(t, r.Prepared.Items(), "gopass")
	if gp.Manager == pkgid.Dnf || gp.Outcome != install.NeedsPerson {
		t.Errorf("gopass %+v", gp)
	}
	wn := gt.NewWorld(t, gt.Machine(t, "rhel-9").With(gt.NixLinux))
	rn := prepare(t, wn, gopassinstall.Options{})
	if s, ok := stepFor(rn, "gopass"); !ok || s.Entry.Manager != pkgid.Nix {
		t.Errorf("rhel with nix: %+v", rn.Prepared.Items())
	}
}

// macOS: brew installs gopass and git; gnupg is not selected (brew's gopass
// brings it); pinentry-mac is suggested as text.
func TestMacOS(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	ready := secretcheck.StoreStatus{State: secretcheck.NoStore, Version: "1.17.5", Executable: "/opt/homebrew/bin/gopass"}
	w.AfterStatus = &ready
	r := prepare(t, w, gopassinstall.Options{})
	if hasItem(r.Prepared.Items(), "gnupg") {
		t.Error("gnupg selected")
	}
	for _, n := range []string{"gopass", "git"} {
		if s, ok := stepFor(r, n); !ok || s.Entry.Manager != pkgid.Brew || s.Elevated {
			t.Errorf("%s: %+v", n, s)
		}
	}
	notes := joined(r.Notes)
	if !strings.Contains(notes, "pinentry-mac") || !strings.Contains(notes, "gnupg is not selected") {
		t.Errorf("notes %q", notes)
	}
	rep := r.Run(context.Background(), install.Terminal{})
	if rep.ExitCode() != 0 {
		t.Fatalf("exit %d %+v", rep.ExitCode(), rep.Items)
	}
	after := r.After(context.Background(), rep)
	if !after.Checked || after.NewTerminal || !strings.Contains(joined(after.Lines), "envmgr secrets setup") {
		t.Errorf("after %+v", after)
	}
	// Run again: everything is present, nothing starts.
	n := len(w.Runner.Attached())
	r2 := prepare(t, w, gopassinstall.Options{})
	if r2.Prepared.Runnable() {
		t.Errorf("second run has steps %+v", r2.Prepared.Steps())
	}
	if len(w.Runner.Attached()) != n {
		t.Error("second prepare attached something")
	}
}

// Windows: winget gopass.gopass and Git.Git; gnupg has no confirmed id, so
// it is manual (S9); after the install "open a new terminal", not failed.
func TestWindowsWinget(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "windows-winget"))
	r := prepare(t, w, gopassinstall.Options{})
	want := map[string]string{"gopass": "gopass.gopass", "git": "Git.Git"}
	for n, id := range want {
		s, ok := stepFor(r, n)
		if !ok || s.Entry.Manager != pkgid.Winget || s.Entry.ID != id {
			t.Errorf("%s: %+v", n, s)
		}
	}
	gpg := item(t, r.Prepared.Items(), "gnupg")
	if gpg.Outcome != install.NeedsPerson || !strings.Contains(gpg.Reason, "https://gnupg.org") {
		t.Errorf("gnupg %+v", gpg)
	}
	rep := r.Run(context.Background(), install.Terminal{})
	if rep.ExitCode() != 3 {
		t.Errorf("exit %d %+v", rep.ExitCode(), rep.Items)
	}
	for _, it := range rep.Items {
		if it.Retry != "" && it.Retry != "envmgr secrets install" {
			t.Errorf("retry %q", it.Retry)
		}
	}
	after := r.After(context.Background(), rep)
	if !after.NewTerminal || !strings.Contains(joined(after.Lines), "Open a new terminal") {
		t.Errorf("after %+v", after)
	}
	if len(rep.NewShell) == 0 {
		t.Error("no NewShell on Windows")
	}

	// gpg found: gnupg is present, exit 0.
	w2 := gt.NewWorld(t, gt.Machine(t, "windows-winget"))
	w2.Bins[`C:\Users\ana\bin\gpg.exe`] = true
	r2 := prepare(t, w2, gopassinstall.Options{})
	if it := item(t, r2.Prepared.Items(), "gnupg"); it.Outcome != install.Already {
		t.Errorf("gnupg %+v", it)
	}
	if rep := r2.Run(context.Background(), install.Terminal{}); rep.ExitCode() != 0 {
		t.Errorf("exit %d %+v", rep.ExitCode(), rep.Items)
	}
}

func TestWindowsScoopAndChoco(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "windows-scoop"))
	r := prepare(t, w, gopassinstall.Options{NoGPG: true})
	if s, ok := stepFor(r, "gopass"); !ok || s.Entry.Manager != pkgid.Scoop || s.Entry.Bucket != "main" {
		t.Errorf("scoop gopass %+v", s)
	}
	if rep := r.Run(context.Background(), install.Terminal{}); rep.ExitCode() != 0 {
		t.Errorf("scoop exit %d %+v", rep.ExitCode(), rep.Items)
	}

	// choco in a normal terminal: needs an elevated one; nothing runs.
	wc := gt.NewWorld(t, gt.Machine(t, "windows-choco"))
	rc := prepare(t, wc, gopassinstall.Options{NoGPG: true})
	if it := item(t, rc.Prepared.Items(), "gopass"); it.Outcome != install.NeedsPerson || !strings.Contains(it.Reason, "elevated") {
		t.Errorf("choco gopass %+v", it)
	}
	if rc.Prepared.Runnable() {
		t.Error("choco runnable from a normal terminal")
	}

	// Elevated: choco runs (marked as administrator).
	fx := gt.Machine(t, "windows-choco")
	fx.Machine.Privilege.Elevated = true
	we := gt.NewWorld(t, fx)
	re := prepare(t, we, gopassinstall.Options{NoGPG: true})
	s, ok := stepFor(re, "gopass")
	if !ok || s.Entry.Manager != pkgid.Choco || !s.Elevated || !strings.Contains(s.Line(), "administrator") {
		t.Fatalf("elevated choco %+v", s)
	}
	// The Secrets tab and secrets install show Lines: the choco plan warns
	// that the administrator PowerShell can load modules from Documents.
	if l := joined(re.Lines()); !strings.Contains(l, `warning: choco runs Windows PowerShell as administrator`) || !strings.Contains(l, `Documents\WindowsPowerShell\Modules`) {
		t.Errorf("choco lines without the module warning:\n%s", l)
	}
	if strings.Contains(joined(r.Lines()), "choco runs Windows PowerShell") {
		t.Error("a scoop plan warns about choco")
	}
	if rep := re.Run(context.Background(), install.Terminal{}); rep.ExitCode() != 0 {
		t.Errorf("choco exit %d %+v", rep.ExitCode(), rep.Items)
	}
	// Unattended without --accept-agreements: choco is not run.
	wu := gt.NewWorld(t, fx)
	ru := prepare(t, wu, gopassinstall.Options{NoGPG: true, Install: install.Options{Unattended: true}})
	if it := item(t, ru.Prepared.Items(), "gopass"); it.Outcome != install.NeedsPerson || !strings.Contains(it.Reason, "--accept-agreements") {
		t.Errorf("unattended choco %+v", it)
	}
}

// An elevated terminal with winget: nothing found through PATH runs without
// --allow-elevated; not even a query.
func TestElevatedWinget(t *testing.T) {
	fx := gt.Machine(t, "windows-winget")
	fx.Machine.Privilege.Elevated = true
	w := gt.NewWorld(t, fx)
	r := prepare(t, w, gopassinstall.Options{})
	if r.Prepared.Runnable() || len(w.Runner.Queries()) != 0 {
		t.Errorf("runnable %v, queries %v", r.Prepared.Runnable(), w.Runner.Queries())
	}
	if got := r.Prepared.AdminRefused(); !slices.Contains(got, "gopass") {
		t.Errorf("admin refused %v", got)
	}
	_ = r.Close()
	r2 := prepare(t, w, gopassinstall.Options{Install: install.Options{AllowElevated: true}})
	if s, ok := stepFor(r2, "gopass"); !ok || !strings.Contains(s.Line(), "administrator") {
		t.Errorf("allowed %+v", s)
	}
}

func TestNixOS(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "nixos"))
	r := prepare(t, w, gopassinstall.Options{NoGPG: true})
	for _, n := range []string{"gopass", "git"} {
		if s, ok := stepFor(r, n); !ok || s.Entry.Manager != pkgid.Nix {
			t.Errorf("%s %+v", n, s)
		}
	}
	if hasItem(r.Prepared.Items(), "gnupg") {
		t.Error("--no-gpg still selected gnupg")
	}
	if rep := r.Run(context.Background(), install.Terminal{}); rep.ExitCode() != 0 {
		t.Errorf("exit %d %+v", rep.ExitCode(), rep.Items)
	}
}

// --via: only that manager, for every part; a manager the machine cannot
// have blocks and runs nothing.
func TestVia(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	r := prepare(t, w, gopassinstall.Options{Via: pkgid.Nix, NoGPG: true})
	for _, n := range []string{"gopass", "git"} {
		if s, ok := stepFor(r, n); !ok || s.Entry.Manager != pkgid.Nix {
			t.Errorf("%s %+v", n, s)
		}
	}
	rep := r.Run(context.Background(), install.Terminal{})
	if it := item(t, rep.Items, "gopass"); it.Outcome != install.Installed {
		t.Errorf("%+v", it)
	}

	wd := gt.NewWorld(t, gt.Machine(t, "debian-13"))
	rd := prepare(t, wd, gopassinstall.Options{Via: pkgid.Winget})
	if rd.Prepared.Runnable() || len(wd.Runner.Queries()) != 0 {
		t.Errorf("via winget on debian ran something")
	}
	if it := item(t, rd.Prepared.Items(), "gopass"); it.Outcome != install.NeedsPerson {
		t.Errorf("%+v", it)
	}

	_, err := gopassinstall.PrepareDetailed(context.Background(), wd.Service, opts(wd, gopassinstall.Options{Via: "apt-get"}))
	if !errors.Is(err, install.ErrRefused) || install.ErrorCode(err) != 2 {
		t.Errorf("bad via: %v", err)
	}
}

// The plan id depends on the options and is the same with or without
// PlanOnly, so --plan and --expect-plan agree.
func TestPlanID(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	a := prepare(t, w, gopassinstall.Options{Install: install.Options{PlanOnly: true}}).Prepared.ID()
	b := prepare(t, w, gopassinstall.Options{Install: install.Options{PlanOnly: true}}).Prepared.ID()
	if a == "" || a != b {
		t.Fatalf("ids %q %q", a, b)
	}
	c := prepare(t, w, gopassinstall.Options{Install: install.Options{ExpectPlan: a}})
	if !c.Prepared.Runnable() {
		t.Error("matching --expect-plan not runnable")
	}
	_ = c.Close()
	if d := prepare(t, w, gopassinstall.Options{NoGPG: true, Via: pkgid.Nix, Install: install.Options{PlanOnly: true}}).Prepared.ID(); d == a {
		t.Error("id ignores --via")
	}
	if u := prepare(t, w, gopassinstall.Options{Install: install.Options{PlanOnly: true, Unattended: true}}).Prepared.ID(); u == a {
		t.Error("id ignores --yes")
	}
	r, err := gopassinstall.PrepareDetailed(context.Background(), w.Service, opts(w, gopassinstall.Options{Install: install.Options{ExpectPlan: strings.Repeat("0", 64)}}))
	if !errors.Is(err, install.ErrPlanChanged) || r == nil || r.Prepared.Runnable() {
		t.Errorf("mismatch: %v %v", err, r)
	}
	if r != nil {
		_ = r.Close()
	}
}

// On every machine fixture, with every extra manager: gopass is never
// planned with apt, never with dnf outside Fedora, and nothing is read
// from a package file or a downloaded catalog.
func TestNeverAptNeverRHELDnf(t *testing.T) {
	for name, fx := range gt.Machines(t) {
		variants := []gt.Fixture{fx}
		if fx.Machine.OS == "linux" {
			variants = append(variants, fx.With(gt.BrewLinux), fx.With(gt.NixLinux))
		}
		for _, extra := range variants {
			w := gt.NewWorld(t, extra)
			r, err := gopassinstall.PrepareDetailed(context.Background(), w.Service, opts(w, gopassinstall.Options{Install: install.Options{PlanOnly: true}}))
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			pl := r.Prepared.Plan()
			if pl.LocalCatalog || pl.ThirdParty || pl.FilePath != "" || pl.RepoFile {
				t.Errorf("%s: plan source %+v %q", name, pl.Catalog, pl.FilePath)
			}
			for _, e := range pl.Entries {
				if e.Name != "gopass" {
					continue
				}
				if e.Manager == pkgid.Apt {
					t.Errorf("%s: gopass with apt (%s)", name, e.Status)
				}
				if e.Manager == pkgid.Dnf && e.Status == plan.Install && fx.Machine.Distro.ID != "fedora" {
					t.Errorf("%s: gopass with dnf", name)
				}
			}
			_ = r.Close()
		}
	}
}

// A cancelled context runs nothing and is the engine's 130.
func TestCancelled(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := gopassinstall.PrepareDetailed(ctx, w.Service, opts(w, gopassinstall.Options{}))
	if install.ErrorCode(err) != 130 || w.Checks() != 0 {
		t.Errorf("err %v, checks %d", err, w.Checks())
	}
}

// In a test binary a nil Status runs no gopass.
func TestNilStatusRunsNothing(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	r, err := gopassinstall.PrepareDetailed(context.Background(), w.Service, gopassinstall.Options{Host: w.Host})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Before.State != secretcheck.Failed {
		t.Errorf("before %+v", r.Before)
	}
}

// A too old or unchecked gopass counts as present (envmgr never upgrades),
// but every adapter says so: a note in the plan lines (secrets install, the
// Secrets tab) and a warning in the report summary (FixReport).
func TestTooOldOrUncheckedGopassIsNoted(t *testing.T) {
	for _, before := range []secretcheck.StoreStatus{
		{State: secretcheck.TooOld, Version: "1.12.0", Executable: "/opt/homebrew/bin/gopass"},
		{State: secretcheck.Failed, Executable: "/opt/homebrew/bin/gopass", Err: errors.New("it crashed")},
	} {
		w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
		w.Runner.Installed[gt.Key(pkgid.Brew, "gopass")] = true
		w.Runner.Installed[gt.Key(pkgid.Brew, "git")] = true
		w.Before = before
		r := prepare(t, w, gopassinstall.Options{NoGPG: true, Install: install.Options{Unattended: true}})
		want := "older than envmgr supports"
		if before.State == secretcheck.Failed {
			want = "could not be checked"
		}
		if !strings.Contains(joined(r.Notes), want) || !strings.Contains(joined(r.Lines()), "Note: the gopass found first on PATH (/opt/homebrew/bin/gopass)") {
			t.Errorf("%v: notes %q", before.State, r.Notes)
		}
		rep := r.FixReport(install.Report{Items: r.Prepared.Items()})
		if !strings.Contains(joined(rep.Warnings), want) {
			t.Errorf("%v: summary warnings %q", before.State, rep.Warnings)
		}
		var b strings.Builder
		_ = rep.WriteSummary(&b)
		if !strings.Contains(b.String(), "warning: the gopass found first on PATH") || item(t, rep.Items, "gopass").Outcome != install.Already {
			t.Errorf("%v: summary %s", before.State, b.String())
		}
		if gopassinstall.StatusNote(secretcheck.StoreStatus{State: secretcheck.NoStore, Version: "1.17.5"}) != "" {
			t.Error("a working gopass gets a note")
		}
	}
}
