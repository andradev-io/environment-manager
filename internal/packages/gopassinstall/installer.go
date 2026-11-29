package gopassinstall

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ErrNoPlan is Command's error before a Plan, after a failed Plan, or when
// the last plan has nothing to run.
var ErrNoPlan = errors.New("no gopass install plan to run: call Plan first (and only run a plan that is not manual)")

// NewInstaller is the Secrets tab's secretcheck.Installer (phase 5 plan,
// section 5, "Secrets tab"). self is envmgr's own executable; s and o are
// as for Prepare. Only o's NoGPG, Via, Install.AcceptAgreements,
// Install.AcceptRepoKeys, Host and Status are used: the tab's plan is an
// attended run (the child asks sudo and the managers' questions on the
// terminal) and never has --allow-elevated, so in an elevated terminal what
// does not need elevation is shown as instructions to use a normal terminal.
//
//   - Plan runs the queries of Prepare (call it asynchronously; it honours
//     ctx) and remembers the plan id. No steps: Manual with the instructions
//     in Lines; else Lines with the elevated commands first and Elevated set.
//   - Command runs no query: `<self> secrets install --expect-plan <id>`
//     with the same --no-gpg, --via, --accept-agreements and
//     --accept-repo-keys the plan was made with, in the cleaned environment,
//     Stdin, Stdout and Stderr unset. ErrNoPlan if no runnable plan was made.
//
// The child exits 0 finished, 1 failed, 2 nothing installed (the plan
// changed or was refused), 3 not finished (follow the instructions), 130
// interrupted.
func NewInstaller(self string, s *packages.Service, o Options) secretcheck.Installer {
	return &installer{self: self, s: s, o: o}
}

type installer struct {
	self string
	s    *packages.Service
	o    Options

	mu      sync.Mutex
	planned bool
	manual  bool
	id      string
}

// planOptions are the options of the tab's plan (and so of the child).
func (i *installer) planOptions() Options {
	o := Options{NoGPG: i.o.NoGPG, Via: i.o.Via, Host: i.o.Host, Status: i.o.Status}
	o.Install = install.Options{
		AcceptAgreements: i.o.Install.AcceptAgreements,
		AcceptRepoKeys:   i.o.Install.AcceptRepoKeys,
		PlanOnly:         true,
	}
	return o
}

func (i *installer) Plan(ctx context.Context) (secretcheck.InstallPlan, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.planned, i.manual, i.id = false, false, ""
	if i.s == nil {
		return secretcheck.InstallPlan{}, errors.New("gopassinstall: no package service")
	}
	r, err := PrepareDetailed(ctx, i.s, i.planOptions())
	if r != nil {
		defer r.Close()
	}
	if err != nil {
		return secretcheck.InstallPlan{}, err
	}
	p := r.Prepared
	out := secretcheck.InstallPlan{Lines: r.Lines()}
	for _, st := range p.Steps() {
		out.Elevated = out.Elevated || st.Elevated
	}
	if len(p.Steps()) == 0 {
		out.Manual = true
		out.Elevated = false
	}
	if !out.Manual && p.ID() == "" {
		return secretcheck.InstallPlan{}, errors.New("gopassinstall: the plan has no id, so it cannot be run")
	}
	i.planned, i.manual, i.id = true, out.Manual, p.ID()
	return out, nil
}

func (i *installer) Command(ctx context.Context) (*exec.Cmd, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.planned || i.manual || i.id == "" {
		return nil, ErrNoPlan
	}
	if i.self == "" {
		return nil, errors.New("gopassinstall: envmgr's own executable is not known")
	}
	args := []string{"secrets", "install", "--expect-plan", i.id}
	args = append(args, flagArgs(i.planOptions())...)
	// Not CommandContext: an installer is never killed; the child owns its
	// own Ctrl-C rules.
	cmd := exec.Command(i.self, args...)
	environ := i.s.Environ
	if environ == nil {
		environ = os.Environ()
	}
	cmd.Env = shell.CleanEnviron(environ)
	return cmd, nil
}

// flagArgs are the flags of o that change the plan id, as
// `envmgr secrets install` takes them.
func flagArgs(o Options) []string {
	var out []string
	if o.NoGPG {
		out = append(out, "--no-gpg")
	}
	if o.Via != "" {
		out = append(out, "--via", string(o.Via))
	}
	if o.Install.AcceptAgreements {
		out = append(out, "--accept-agreements")
	}
	if o.Install.AcceptRepoKeys {
		out = append(out, "--accept-repo-keys")
	}
	if o.Install.AllowElevated {
		out = append(out, "--allow-elevated")
	}
	return out
}
