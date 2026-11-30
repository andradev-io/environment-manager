package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// gitInstallHint is the manual instruction for a missing git (envmgr never
// installs it).
const gitInstallHint = "install git from https://git-scm.com/downloads (or your system's package manager), then run envmgr setup again"

// Check is the machine check (plan section 5, "check"). It changes nothing
// and has no operation: what it finds is advice; the steps that depend on it
// show their own state.
type Check struct{ d *deps }

func (c *Check) ID() setup.ID      { return setup.IDCheck }
func (c *Check) Title() string     { return "Check this machine" }
func (c *Check) After() []setup.ID { return nil }

// Programs: git --version runs from PATH; on Windows the system's
// powershell.exe reads the execution policy.
func (c *Check) Programs() []string {
	if ps := c.d.sys.powerShell(); ps != "" {
		return []string{"git", ps}
	}
	return []string{"git"}
}

func (c *Check) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	m := env.Machine
	st := setup.Status{State: setup.StateDone, Summary: describeMachine(m)}
	add := func(f setup.Finding) { st.Findings = append(st.Findings, f) }
	for _, w := range m.Warnings {
		add(setup.Finding{State: setup.StateUnknown, Item: "system", Detail: "could not read: " + w})
	}

	add(c.gitFinding(ctx, env))
	add(c.envmgrFinding(env))
	add(homeFinding(env))
	if m.OS == "windows" {
		add(c.symlinkFinding())
	}
	add(shellsFinding(m))
	if m.OS == "windows" {
		if f, ok := c.policyFinding(ctx, env); ok {
			add(f)
		}
	}
	if m.WSL {
		add(setup.Finding{State: setup.StateDone, Item: "WSL", Detail: "this Linux is a machine of its own: its home, ENVMGR_HOME, hook and gopass are separate from Windows, and it does not follow the Windows tray"})
	}
	if exe := c.d.o.Hook.Exe; exe != "" {
		if dir, tmp := temporaryBinary(exe, env.Environ, c.d.sys.tempDir()); tmp {
			add(setup.Finding{State: setup.StateBlocked, Item: "envmgr", Detail: "runs from " + dir + " (a temporary build, e.g. go run): the hook step cannot store its path",
				Fix: "install envmgr (scripts/install.sh or install.ps1, or make build) and run the installed binary"})
		}
	}
	return st, ctx.Err()
}

// Prepare: the check has nothing to run.
func (c *Check) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	return nil, nil
}

func describeMachine(m platform.Machine) string {
	parts := []string{m.OS}
	if m.OS == "linux" && m.Distro.ID != "" {
		d := m.Distro.ID
		if m.Distro.VersionID != "" {
			d += " " + m.Distro.VersionID
		}
		parts[0] = "linux (" + d + ")"
	}
	if m.WSL {
		parts = append(parts, "WSL")
	}
	if m.Arch != "" {
		parts = append(parts, m.Arch)
	}
	switch {
	case m.OS == "windows" && m.Privilege.Elevated:
		parts = append(parts, "elevated (administrator)")
	case m.OS == "windows":
		parts = append(parts, "not elevated")
	case m.Privilege.Root:
		parts = append(parts, "root")
	default:
		parts = append(parts, "not root")
	}
	return strings.Join(parts, ", ")
}

// gitFinding reports git's version. It runs git only when programs may run.
func (c *Check) gitFinding(ctx context.Context, env *setup.Env) setup.Finding {
	f := setup.Finding{Item: "git"}
	path, err := c.d.sys.lookPath("git")
	if err != nil {
		f.State, f.Detail, f.Fix = setup.StateBlocked, "not found: cloning or pulling a dotfiles repository is not possible (registering a folder works)", gitInstallHint
		return f
	}
	if env.ProgramsNotAllowed {
		f.State, f.Detail = setup.StateUnknown, "unknown: not checked as administrator ("+path+")"
		return f
	}
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	out, err := c.d.sys.output(qctx, []string{path, "--version"}, env.Environ)
	if err != nil {
		f.State, f.Detail = setup.StateUnknown, "found at "+path+", but `git --version` failed: "+err.Error()
		return f
	}
	f.State, f.Detail = setup.StateDone, strings.TrimSpace(firstLine(out))+" ok"
	return f
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimRight(line, "\r")
}

// envmgrFinding says whether the envmgr found on PATH is this binary.
func (c *Check) envmgrFinding(env *setup.Env) setup.Finding {
	f := setup.Finding{Item: "envmgr"}
	exe := c.d.o.Hook.Exe
	if exe == "" {
		f.State, f.Detail = setup.StateUnknown, "cannot tell where this envmgr binary is"
		return f
	}
	onPath, err := c.d.sys.lookPath("envmgr")
	if err != nil {
		f.State, f.Detail = setup.StateTodo, exe+" (not on PATH)"
		f.Fix = "add " + filepath.Dir(exe) + " to PATH so that new shells find envmgr"
		return f
	}
	a, errA := os.Stat(exe)
	b, errB := os.Stat(onPath)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		f.State, f.Detail = setup.StateDone, exe+" (on PATH)"
		return f
	}
	f.State, f.Detail = setup.StateTodo, exe+"; PATH finds another envmgr first: "+onPath
	f.Fix = "put " + filepath.Dir(exe) + " before " + filepath.Dir(onPath) + " on PATH, or remove the other one"
	return f
}

// homeFinding says where ENVMGR_HOME is and whether it can be written (by
// permission, nothing is written).
func homeFinding(env *setup.Env) setup.Finding {
	f := setup.Finding{Item: "ENVMGR_HOME"}
	if env.Store == nil || env.Store.Dir == "" {
		f.State, f.Detail = setup.StateUnknown, "no envmgr home folder"
		return f
	}
	dir := env.Store.Dir
	set := ""
	if v, ok := lookupEnv(env.Environ, "ENVMGR_HOME"); ok && v != "" {
		set = " (set by $ENVMGR_HOME: a new shell without it uses another folder)"
	}
	probe, exists := dir, true
	for {
		fi, err := os.Stat(probe)
		if err == nil {
			if !fi.IsDir() {
				f.State, f.Detail = setup.StateBlocked, dir+": "+probe+" is not a folder"+set
				f.Fix = "move that file away or set ENVMGR_HOME to another folder"
				return f
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			f.State, f.Detail = setup.StateUnknown, dir+": "+err.Error()+set
			return f
		}
		exists = false
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	ok, why := writableDir(probe)
	switch {
	case !ok:
		f.State, f.Detail = setup.StateBlocked, dir+": cannot be written ("+why+")"+set
		f.Fix = "fix the folder's permissions or set ENVMGR_HOME to a folder you own"
	case !exists:
		f.State, f.Detail = setup.StateDone, dir+" (created when needed)"+set
	default:
		f.State, f.Detail = setup.StateDone, dir+set
		if why != "" {
			f.Detail += " (write access " + why + ")"
		}
	}
	return f
}

func (c *Check) symlinkFinding() setup.Finding {
	ok, err := c.d.sys.symlinks()
	switch {
	case err != nil:
		return setup.Finding{State: setup.StateUnknown, Item: "symlinks", Detail: "could not test: " + err.Error()}
	case ok:
		return setup.Finding{State: setup.StateDone, Item: "symlinks", Detail: "allowed"}
	default:
		return setup.Finding{State: setup.StateDone, Item: "symlinks", Detail: "not allowed (Developer Mode is off): dotfiles can be copied instead"}
	}
}

func shellsFinding(m platform.Machine) setup.Finding {
	var names []string
	for _, s := range m.Shells {
		names = append(names, shellLabel(s))
	}
	if len(names) == 0 {
		return setup.Finding{State: setup.StateUnknown, Item: "shells", Detail: "none found"}
	}
	return setup.Finding{State: setup.StateDone, Item: "shells", Detail: strings.Join(names, ", ")}
}

func shellLabel(s platform.Shell) string {
	switch s.Variant {
	case "windows-powershell":
		return "Windows PowerShell 5.1"
	case "pwsh":
		return "PowerShell 7"
	case "git-bash":
		return "Git Bash"
	}
	return string(s.Kind)
}

// policyFinding warns when Windows PowerShell will not run profile scripts.
// The policy is only read; changing it is the user's choice.
func (c *Check) policyFinding(ctx context.Context, env *setup.Env) (setup.Finding, bool) {
	if !hasShellVariant(env.Machine, shell.PowerShell, "windows-powershell") {
		return setup.Finding{}, false
	}
	p, err := c.d.executionPolicy(ctx, env)
	if errors.Is(err, errNotCheckedAsAdmin) {
		return setup.Finding{State: setup.StateUnknown, Item: "policy", Detail: "Windows PowerShell execution policy unknown: not checked as administrator"}, true
	}
	if err != nil {
		return setup.Finding{State: setup.StateUnknown, Item: "policy", Detail: "Windows PowerShell execution policy: unknown (" + err.Error() + ")"}, true
	}
	if policyBlocksProfiles(p) {
		return setup.Finding{State: setup.StateTodo, Item: "policy",
			Detail: fmt.Sprintf("Windows PowerShell policy is %s: profile scripts will not run", p),
			Fix:    "changing it is your choice: Set-ExecutionPolicy -Scope CurrentUser RemoteSigned"}, true
	}
	return setup.Finding{State: setup.StateDone, Item: "policy", Detail: "Windows PowerShell execution policy: " + p}, true
}

func hasShellVariant(m platform.Machine, k shell.Kind, variant string) bool {
	for _, s := range m.Shells {
		if s.Kind == k && (variant == "" || s.Variant == variant) {
			return true
		}
	}
	return false
}
