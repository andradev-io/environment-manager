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
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/shell"
)

const self = "/opt/envmgr/envmgr"

func TestInstallerCommandNeedsPlan(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	in := gopassinstall.NewInstaller(self, w.Service, opts(w, gopassinstall.Options{}))
	if _, err := in.Command(context.Background()); !errors.Is(err, gopassinstall.ErrNoPlan) {
		t.Errorf("Command before Plan: %v", err)
	}
	if n := len(w.Runner.Queries()) + w.Checks(); n != 0 {
		t.Errorf("Command ran %d queries", n)
	}
}

func TestInstallerPlanAndCommand(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	o := opts(w, gopassinstall.Options{NoGPG: true, Via: pkgid.Brew, Install: install.Options{
		AcceptAgreements: true, AcceptRepoKeys: true, AllowElevated: true, Unattended: true, Ask: true, Refresh: true, ExpectPlan: "x",
	}})
	in := gopassinstall.NewInstaller(self, w.Service, o)
	ip, err := in.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ip.Manual || ip.Elevated || !strings.Contains(joined(ip.Lines), "brew install --formula gopass") {
		t.Errorf("plan %+v", ip)
	}
	q := len(w.Runner.Queries())
	checks := w.Checks()
	cmd, err := in.Command(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Runner.Queries()) != q || w.Checks() != checks {
		t.Error("Command ran a query")
	}
	if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil || cmd.Process != nil {
		t.Errorf("command has its streams set or was started: %+v", cmd)
	}
	if cmd.Path != self && !strings.HasSuffix(cmd.Path, "envmgr") {
		t.Errorf("path %q", cmd.Path)
	}
	args := cmd.Args[1:]
	if len(args) < 4 || args[0] != "secrets" || args[1] != "install" || args[2] != "--expect-plan" || len(args[3]) != 64 {
		t.Fatalf("args %q", args)
	}
	rest := args[4:]
	for _, f := range []string{"--no-gpg", "--via", "brew", "--accept-agreements", "--accept-repo-keys"} {
		if !slices.Contains(rest, f) {
			t.Errorf("args %q lack %s", rest, f)
		}
	}
	for _, f := range []string{"--allow-elevated", "--yes", "--ask", "--refresh", "--plan"} {
		if slices.Contains(rest, f) {
			t.Errorf("args %q have %s", rest, f)
		}
	}
	if strings.Join(cmd.Env, "\n") != strings.Join(shell.CleanEnviron(w.Service.Environ), "\n") {
		t.Errorf("env %q", cmd.Env)
	}

	// The child's plan: the same flags, attended, --expect-plan with the id:
	// it matches and runs.
	child := opts(w, gopassinstall.Options{NoGPG: true, Via: pkgid.Brew, Install: install.Options{
		AcceptAgreements: true, AcceptRepoKeys: true, ExpectPlan: args[3],
	}})
	r, err := gopassinstall.PrepareDetailed(context.Background(), w.Service, child)
	if err != nil {
		t.Fatalf("child prepare: %v", err)
	}
	defer r.Close()
	if !r.Prepared.Runnable() {
		t.Error("child plan does not run")
	}
}

// Debian: Manual with the setup text; Command refuses.
func TestInstallerManual(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "debian-13"))
	in := gopassinstall.NewInstaller(self, w.Service, opts(w, gopassinstall.Options{}))
	ip, err := in.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ip.Manual || ip.Elevated || !strings.Contains(joined(ip.Lines), "packages.gopass.pw") {
		t.Errorf("plan %+v", ip)
	}
	if _, err := in.Command(context.Background()); !errors.Is(err, gopassinstall.ErrNoPlan) {
		t.Errorf("Command on a manual plan: %v", err)
	}
}

// An elevated terminal: the tab's plan never has --allow-elevated, so
// winget is shown as "use a normal terminal", and nothing is queried.
func TestInstallerElevatedTerminal(t *testing.T) {
	fx := gt.Machine(t, "windows-winget")
	fx.Machine.Privilege.Elevated = true
	w := gt.NewWorld(t, fx)
	in := gopassinstall.NewInstaller(self, w.Service, opts(w, gopassinstall.Options{Install: install.Options{AllowElevated: true}}))
	ip, err := in.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !ip.Manual || !strings.Contains(joined(ip.Lines), "normal terminal") || len(w.Runner.Queries()) != 0 {
		t.Errorf("plan %+v, queries %v", ip, w.Runner.Queries())
	}

	// choco in an elevated terminal: runnable and elevated.
	fc := gt.Machine(t, "windows-choco")
	fc.Machine.Privilege.Elevated = true
	wc := gt.NewWorld(t, fc)
	ic := gopassinstall.NewInstaller(self, wc.Service, opts(wc, gopassinstall.Options{NoGPG: true}))
	pc, err := ic.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pc.Manual || !pc.Elevated {
		t.Errorf("choco plan %+v", pc)
	}
	cmd, err := ic.Command(context.Background())
	if err != nil || slices.Contains(cmd.Args, "--allow-elevated") {
		t.Errorf("choco command %v %v", cmd, err)
	}
}

// Plan honours its context; a failed Plan forgets the previous one.
func TestInstallerPlanCancelled(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	in := gopassinstall.NewInstaller(self, w.Service, opts(w, gopassinstall.Options{}))
	if _, err := in.Plan(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := in.Plan(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled plan: %v", err)
	}
	if _, err := in.Command(context.Background()); !errors.Is(err, gopassinstall.ErrNoPlan) {
		t.Errorf("Command after a failed Plan: %v", err)
	}
}

// Both entry points give the same commands on every fixture: the tab's
// plan (NewInstaller) and Prepare with the same options (the wizard).
func TestAdaptersAgree(t *testing.T) {
	for name, fx := range gt.Machines(t) {
		w := gt.NewWorld(t, fx)
		in := gopassinstall.NewInstaller(self, w.Service, opts(w, gopassinstall.Options{}))
		ip, err := in.Plan(context.Background())
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		p, err := gopassinstall.Prepare(context.Background(), w.Service, opts(w, gopassinstall.Options{Install: install.Options{PlanOnly: true}}))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		lines := joined(ip.Lines)
		for _, s := range p.Steps() {
			if !strings.Contains(lines, s.Line()) {
				t.Errorf("%s: tab lines lack %s", name, s.Line())
			}
		}
		if ip.Manual != (len(p.Steps()) == 0) {
			t.Errorf("%s: manual %v, steps %d", name, ip.Manual, len(p.Steps()))
		}
		_ = p.Close()
	}
}
