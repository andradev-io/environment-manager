// Package gopassinstall installs gopass (phase 5 plan, section 5): a fixed
// selection (gopass, git and, unless --no-gpg, gnupg) run through the
// packages service and the install engine, so there is no second list of
// install commands. It is shared by `envmgr secrets install`, the Secrets
// tab (NewInstaller) and the setup wizard (which wraps Prepare itself).
//
// What it adds to the engine:
//
//   - The request is always the built-in catalog with no package file read
//     (Request{BuiltinOnly, IgnoreFile}): this installs the program that
//     reads secrets, so neither a downloaded catalog nor a package file may
//     choose what "gopass" means.
//   - gopass on Debian, Ubuntu and their derivatives is never installed with
//     apt (the distro package of that name is an unrelated tool), and on the
//     RHEL family never with dnf. The catalog and the planner already ensure
//     both (apt's deny list, dnf's minVersion fedora); Prepare checks it again
//     and refuses a plan that breaks it.
//   - An unrelated gopass already on PATH (one whose version does not parse)
//     does not count as installed.
//   - gnupg has no confirmed catalog id (phase 5 plan S9): without a gpg it is
//     shown as manual; nothing is guessed. brew's gopass depends on gnupg, so
//     it is not selected when brew installs gopass.
//   - After a run, Result.After checks gopass again (secretcheck.Status).
//
// It does not import internal/setup.
package gopassinstall

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// The names of the selection.
const (
	Gopass = "gopass"
	Git    = "git"
	GnuPG  = "gnupg"
)

// Options are the person's choices (flags only).
type Options struct {
	// NoGPG (--no-gpg): do not select gnupg (age users).
	NoGPG bool
	// Via (--via): only this manager, for every part; no fallback.
	Via pkgid.Manager
	// Install are the engine options. RetryCommand, Save, GroupsRemembered
	// and NewSource are set by this package and ignored here.
	Install install.Options

	// Host is the engine's test seam; nil is the real machine.
	Host *install.Host
	// Status checks gopass (before planning, and in Result.After); nil is
	// secretcheck.Status in the service's environment. In a test binary a nil
	// Status reports Failed and runs nothing, so no test starts a real
	// gopass by forgetting a fake.
	Status func(context.Context) secretcheck.StoreStatus
}

// Result is a prepared gopass install with what the commands show around
// it. Close it.
type Result struct {
	// Prepared is the engine's plan; it runs only through Result.Run (or
	// Prepared.Run, then fix the retries with Result.FixReport).
	Prepared *install.Prepared
	// Before is gopass as found before planning.
	Before secretcheck.StoreStatus
	// Notes are envmgr's remarks about the selection (an unrelated gopass,
	// gnupg left to brew, pinentry-mac). Safe for a terminal.
	Notes []string
	// Manual are the instructions for what envmgr does not run: each part
	// that needs a person with its reason and command, and the gopass setup
	// text on the Debian family. Shown, never run. Safe for a terminal.
	Manual []string

	retry  string
	extra  []string // the Debian setup text (also in Manual)
	status func(context.Context) secretcheck.StoreStatus
}

// Close releases the install lock (when one was taken).
func (r *Result) Close() error {
	if r == nil || r.Prepared == nil {
		return nil
	}
	return r.Prepared.Close()
}

// ErrSelection is matched by a refusal of this package: a plan that breaks
// the gopass rules (apt on Debian, dnf outside Fedora) or a bad --via.
var ErrSelection = errors.New("refused gopass install plan")

// refusal matches install.ErrRefused (exit 2) and ErrSelection.
type refusal struct{ msg string }

func (e *refusal) Error() string { return e.msg }
func (e *refusal) Is(t error) bool {
	return t == install.ErrRefused || t == install.ErrOptions || t == ErrSelection
}

// Prepare is PrepareDetailed without the notes: the Secrets tab and the
// wizard adapter call it when they need only the engine's plan. Close the
// result (Prepared.Close).
func Prepare(ctx context.Context, s *packages.Service, o Options) (*install.Prepared, error) {
	r, err := PrepareDetailed(ctx, s, o)
	if r == nil {
		return nil, err
	}
	return r.Prepared, err
}

// PrepareDetailed plans the gopass install on this machine and turns it
// into the engine's steps (install.Host.Prepare). It runs gopass once
// (secretcheck.Status, never prompts) and the managers' read-only queries.
//
// Errors are the engine's (install.ErrorCode maps them: a refusal is 2, a
// cancel 130, else 1), plus a refusal matching ErrSelection. With
// install.ErrPlanChanged the Result is returned too (it runs nothing) so
// the caller can show the new plan.
func PrepareDetailed(ctx context.Context, s *packages.Service, o Options) (*Result, error) {
	if s == nil {
		return nil, errors.New("gopassinstall: no package service")
	}
	if o.Via != "" && !pkgid.Known(o.Via) {
		return nil, &refusal{msg: fmt.Sprintf("--via %s is not a package manager envmgr knows", packages.Safe(string(o.Via)))}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	status := o.Status
	if status == nil {
		status = defaultStatus(s)
	}
	before := status(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	svc := s
	var notes []string
	if n := StatusNote(before); n != "" {
		notes = append(notes, n)
	}
	if before.State == secretcheck.UnknownVersion && before.Executable != "" {
		svc = hidingBinary(s, before.Executable)
		notes = append(notes, fmt.Sprintf("%s is not counted as gopass: `gopass --version` printed no version envmgr understands (on Debian and Ubuntu the distro package named gopass is an unrelated tool).", packages.Safe(before.Executable)))
	}

	names := []string{Gopass, Git}
	if !o.NoGPG {
		brew, err := gopassFromBrew(ctx, svc, o)
		if err != nil {
			return nil, err
		}
		if brew {
			notes = append(notes, "gnupg is not selected: Homebrew's gopass brings GnuPG with it.")
		} else {
			names = append(names, GnuPG)
		}
	}

	io := o.Install
	io.RetryCommand = retryCommand(o)
	io.Save, io.GroupsRemembered, io.NewSource = false, false, false
	host := o.Host
	if host == nil {
		host = &install.Host{}
	}
	req := packages.Request{Names: names, BuiltinOnly: true, IgnoreFile: true, Via: o.Via}
	p, err := host.Prepare(ctx, svc, req, io)
	if err != nil {
		if p != nil && errors.Is(err, install.ErrPlanChanged) {
			r := newResult(p, before, notes, io.RetryCommand, status)
			return r, err
		}
		if p != nil {
			_ = p.Close()
		}
		return nil, err
	}
	if gerr := guard(p); gerr != nil {
		_ = p.Close()
		return nil, gerr
	}
	return newResult(p, before, notes, io.RetryCommand, status), nil
}

func newResult(p *install.Prepared, before secretcheck.StoreStatus, notes []string, retry string, status func(context.Context) secretcheck.StoreStatus) *Result {
	r := &Result{Prepared: p, Before: before, Notes: notes, retry: retry, status: status}
	pl := p.Plan()
	for _, st := range p.Steps() {
		if st.Kind == install.StepInstall && st.Entry.Name == Gopass && st.Entry.Manager == pkgid.Brew && pl.Machine.OS == "darwin" {
			r.Notes = append(r.Notes, "gopass's documentation advises pinentry-mac for the passphrase prompt on macOS; envmgr does not install it (brew install pinentry-mac, if you want it).")
		}
	}
	r.Manual, r.extra = manualLines(p)
	return r
}

// StatusNote is the warning about gopass as found before planning, for every
// adapter (secrets install, the Secrets tab, the wizard): a gopass that is
// too old, or that could not be checked, still counts as present, because
// envmgr never upgrades anything. Empty for the other states. Safe for a
// terminal.
func StatusNote(s secretcheck.StoreStatus) string {
	where := "the gopass found first on PATH"
	if s.Executable != "" {
		where += " (" + packages.Safe(s.Executable) + ")"
	}
	switch s.State {
	case secretcheck.TooOld:
		return where + " is older than envmgr supports (" + packages.Safe(secretcheck.Hint(s)) +
			"). It counts as present and envmgr does not upgrade it; update it yourself."
	case secretcheck.Failed:
		return where + " could not be checked: " + packages.Safe(secretcheck.Hint(s)) +
			". If it is found it counts as present, but whether it works is not known; check it with `envmgr secrets status`."
	}
	return ""
}

// defaultStatus is secretcheck.Status in the service's environment; in a
// test binary it runs nothing.
func defaultStatus(s *packages.Service) func(context.Context) secretcheck.StoreStatus {
	if testing.Testing() {
		return func(context.Context) secretcheck.StoreStatus {
			return secretcheck.StoreStatus{State: secretcheck.Failed, Err: errors.New("a test gave no gopass check: no gopass is run in tests")}
		}
	}
	environ := s.Environ
	return func(ctx context.Context) secretcheck.StoreStatus {
		return secretcheck.Status(ctx, secretcheck.Env{Environ: environ})
	}
}

// hidingBinary is a copy of s whose presence lookups do not see path (an
// unrelated gopass): the plan then does not count it as installed.
func hidingBinary(s *packages.Service, path string) *packages.Service {
	cp := *s
	stat := s.Stat
	if stat == nil {
		stat = os.Stat
	}
	hidden := cleanPath(path)
	cp.Stat = func(p string) (fs.FileInfo, error) {
		if cleanPath(p) == hidden {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		}
		return stat(p)
	}
	return &cp
}

func cleanPath(p string) string {
	if runtime.GOOS == "windows" || strings.Contains(p, `\`) {
		return strings.ToLower(filepath.Clean(strings.ReplaceAll(p, "/", `\`)))
	}
	return filepath.Clean(p)
}

// gopassFromBrew reports whether the plan installs gopass with brew (a plan
// only: no query, no process).
func gopassFromBrew(ctx context.Context, s *packages.Service, o Options) (bool, error) {
	mode := manager.Mode{Unattended: o.Install.Unattended, Ask: o.Install.Ask, AcceptAgreements: o.Install.AcceptAgreements, AcceptRepoKeys: o.Install.AcceptRepoKeys}
	res, err := s.PlanDetailed(ctx, packages.Request{Names: []string{Gopass}, BuiltinOnly: true, IgnoreFile: true, Via: o.Via}, mode)
	if err != nil {
		return false, err
	}
	for _, e := range res.Plan.Entries {
		if e.Name == Gopass && e.Status == plan.Install && e.Manager == pkgid.Brew {
			return true, nil
		}
	}
	return false, nil
}

// guard refuses a plan that would install gopass with apt (anywhere: the
// Debian and Ubuntu package is an unrelated tool) or with dnf outside
// Fedora (the RHEL family has no gopass package). The catalog and planner
// never produce one; this is the second line.
func guard(p *install.Prepared) error {
	m := p.Plan().Machine
	for _, st := range p.Steps() {
		if st.Kind != install.StepInstall || st.Entry.Name != Gopass {
			continue
		}
		switch {
		case st.Entry.Manager == pkgid.Apt:
			return &refusal{msg: "envmgr never installs gopass with apt: the Debian and Ubuntu package named gopass is an unrelated tool; nothing was run"}
		case st.Entry.Manager == pkgid.Dnf && m.Distro.ID != "fedora":
			return &refusal{msg: "envmgr installs gopass with dnf on Fedora only (the RHEL family has no gopass package); nothing was run"}
		}
	}
	return nil
}

// retryCommand is what a person runs again: the same command with the
// flags that choose what is installed.
func retryCommand(o Options) string {
	cmd := "envmgr secrets install"
	if o.NoGPG {
		cmd += " --no-gpg"
	}
	if o.Via != "" {
		cmd += " --via " + packages.Safe(string(o.Via))
	}
	return cmd
}

// Run runs the prepared steps (install.Prepared.Run) and fixes the retry
// commands of the report (FixReport). Call it only after a person confirmed,
// or under --yes or a matching --expect-plan.
func (r *Result) Run(ctx context.Context, t install.Terminal) install.Report {
	return r.FixReport(r.Prepared.Run(ctx, t))
}

// FixReport replaces the engine's retry commands ("<command> <name>") with
// this command, which takes no names, and adds the warning about a too old
// or unchecked gopass (StatusNote) to the report's warnings, so the summary
// says it too.
func (r *Result) FixReport(rep install.Report) install.Report {
	items := make([]install.Item, len(rep.Items))
	copy(items, rep.Items)
	for i := range items {
		if items[i].Retry != "" {
			items[i].Retry = r.retry
		}
	}
	rep.Items = items
	if n := StatusNote(r.Before); n != "" {
		rep.Warnings = append(append([]string(nil), rep.Warnings...), n)
	}
	return rep
}

// After is gopass as checked after a run, with what to tell the person.
type After struct {
	// Checked: gopass was checked again (only after something was installed).
	Checked bool
	Status  secretcheck.StoreStatus
	// NewTerminal: gopass was installed but this process cannot see it yet
	// (Windows: the new PATH reaches only new terminals). Not a failure.
	NewTerminal bool
	// Lines are for stderr; safe for a terminal.
	Lines []string
}

// After checks gopass again when the report installed anything (the phase 2
// secretcheck.Status) and says what is left: open a new terminal (Windows,
// or gopass not on PATH yet), another gopass still found first, or set up a
// store with envmgr secrets setup. It never changes the exit code.
func (r *Result) After(ctx context.Context, rep install.Report) After {
	var out After
	installed := map[string]bool{}
	for _, it := range rep.Items {
		if it.Outcome == install.Installed {
			installed[it.Name] = true
		}
	}
	if len(installed) == 0 {
		return out
	}
	m := r.Prepared.Plan().Machine
	gopassMgr := pkgid.Manager("")
	for _, it := range rep.Items {
		if it.Name == Gopass {
			gopassMgr = it.Manager
		}
	}
	out.Checked = true
	out.Status = r.status(ctx)
	s := out.Status
	switch s.State {
	case secretcheck.Ready:
		out.Lines = append(out.Lines, "gopass "+packages.Safe(s.Version)+" is ready.")
	case secretcheck.NoStore:
		out.Lines = append(out.Lines, "gopass "+packages.Safe(s.Version)+" works but has no password store yet: set one up with `envmgr secrets setup` (envmgr never copies keys).")
	case secretcheck.NotInstalled:
		if installed[Gopass] || m.OS == "windows" {
			out.NewTerminal = true
			msg := "gopass was installed, but this terminal does not find it yet: open a new terminal, then check it with `envmgr secrets status`."
			if m.OS == "windows" {
				msg = "Open a new terminal: on Windows programs started before an install (this terminal and the tray included) do not see the new PATH, and gopass finds gpg only through PATH. Then check it with `envmgr secrets status`."
			}
			out.Lines = append(out.Lines, msg)
		}
	case secretcheck.UnknownVersion:
		w := "the gopass found first on PATH"
		if s.Executable != "" {
			w += " (" + packages.Safe(s.Executable) + ")"
		}
		w += " is not gopass (perhaps the unrelated Debian and Ubuntu tool)"
		if installed[Gopass] && gopassMgr != "" {
			w += ", so the gopass " + packages.Safe(string(gopassMgr)) + " installed is not the one that runs: put " + packages.Safe(string(gopassMgr)) + "'s folder before it in PATH, or remove that program yourself"
		}
		out.Lines = append(out.Lines, "warning: "+w+".")
	case secretcheck.TooOld:
		out.Lines = append(out.Lines, "warning: the gopass found first on PATH is "+packages.Safe(s.Version)+", older than envmgr supports: "+packages.Safe(secretcheck.Hint(s))+".")
	default:
		out.Lines = append(out.Lines, "gopass could not be checked: "+packages.Safe(secretcheck.Hint(s))+".")
	}
	return out
}

// DebianFamily reports a Debian, Ubuntu or derivative machine (its ID or
// ID_LIKE).
func DebianFamily(m platform.Machine) bool {
	if m.OS != "linux" {
		return false
	}
	ids := append([]string{m.Distro.ID}, m.Distro.IDLike...)
	for _, id := range ids {
		if id == "debian" || id == "ubuntu" {
			return true
		}
	}
	return false
}
