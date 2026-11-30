package steps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Time limits of the read-only queries Detect runs.
const (
	queryTimeout  = 15 * time.Second
	keyTimeout    = 3 * time.Second
	queryWaitDone = 5 * time.Second
	maxQueryOut   = 64 << 10
)

// system is every probe the steps make of the machine; tests replace the
// fields. Each probe only reads (the symlink probe writes in a new temporary
// folder it removes again).
type system struct {
	// lookPath finds a program on PATH (exec.LookPath). Finding runs nothing.
	lookPath func(name string) (string, error)
	// output runs a read-only query (argv[0] is a path) with environ ("nil" =
	// os.Environ()), no stdin, and returns its standard output. ctx bounds it.
	output func(ctx context.Context, argv []string, environ []string) (string, error)
	// symlinks reports whether this process may create symbolic links
	// (Windows: Developer Mode or elevation); true elsewhere.
	symlinks func() (bool, error)
	// tempDir is the system temporary folder.
	tempDir func() string
	// systemDir is Windows' System32 folder ("" elsewhere), where only
	// administrators can write: a program there may run in an elevated
	// process.
	systemDir func() string

	policyOnce sync.Once
	policy     string
	policyErr  error
}

func realSystem() *system {
	return &system{
		lookPath:  exec.LookPath,
		output:    runQuery,
		symlinks:  probeSymlinks,
		tempDir:   os.TempDir,
		systemDir: systemDirectory,
	}
}

// limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	b   bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		if len(p) > room {
			l.b.Write(p[:room])
		} else {
			l.b.Write(p)
		}
	}
	return len(p), nil
}

func runQuery(ctx context.Context, argv []string, environ []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("no program")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = environ
	cmd.Stdin = nil
	out := &limitedBuffer{max: maxQueryOut}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = queryWaitDone
	if dir, err := os.MkdirTemp("", "envmgr-query-"); err == nil {
		// An empty folder: a query never starts inside a repository whose
		// configuration could name programs to run.
		defer os.Remove(dir)
		cmd.Dir = dir
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return out.b.String(), err
}

// probeSymlinks creates a symlink in a new temporary folder and removes the
// folder again. Only Windows needs it.
func probeSymlinks() (bool, error) {
	if runtime.GOOS != "windows" {
		return true, nil
	}
	dir, err := os.MkdirTemp("", "envmgr-symlink-probe-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		return false, err
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		return false, nil
	}
	return true, nil
}

// errNotCheckedAsAdmin: a program was not run because this elevated process
// was not allowed to run programs (setup.Env.ProgramsNotAllowed).
var errNotCheckedAsAdmin = errors.New("not checked as administrator")

// powerShell is the system's own Windows PowerShell (System32), "" when this
// is not Windows. Only administrators can write there, but what it loads at
// start is chosen by its environment and its module path: see
// executionPolicy.
func (s *system) powerShell() string {
	dir := s.systemDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe")
}

// executionPolicy is the Windows PowerShell policy probe of a step: no
// program runs when this elevated process may not run programs (it is
// declared in Programs, so the runner's question names it).
func (d *deps) executionPolicy(ctx context.Context, env *setup.Env) (string, error) {
	if env.ProgramsNotAllowed {
		return "", errNotCheckedAsAdmin
	}
	return d.sys.executionPolicy(ctx, env.Environ)
}

// executionPolicy returns Windows PowerShell's effective execution policy
// (Get-ExecutionPolicy), read once per run with the system's own
// powershell.exe: no profile, no prompt, the module path limited to the
// system's modules, module auto-loading off and the cmdlet's own module
// imported by its full System32 path, and none of the variables that change
// the answer or load code into the .NET runtime (policyEnviron).
func (s *system) executionPolicy(ctx context.Context, environ []string) (string, error) {
	s.policyOnce.Do(func() {
		ps := s.powerShell()
		if ps == "" {
			s.policyErr = errors.New("not Windows")
			return
		}
		if environ == nil {
			environ = os.Environ()
		}
		modules := filepath.Join(s.systemDir(), "WindowsPowerShell", "v1.0", "Modules")
		security := filepath.Join(modules, "Microsoft.PowerShell.Security")
		script := "$PSModuleAutoLoadingPreference = 'None'; " +
			"Import-Module -Name " + shell.PowerShellArg(security) + " -ErrorAction Stop; " +
			`Microsoft.PowerShell.Security\Get-ExecutionPolicy`
		qctx, cancel := context.WithTimeout(ctx, queryTimeout)
		defer cancel()
		out, err := s.output(qctx, []string{ps, "-NoProfile", "-NonInteractive", "-Command", script}, policyEnviron(environ, modules))
		s.policy, s.policyErr = strings.TrimSpace(out), err
		if err == nil && s.policy == "" {
			s.policyErr = errors.New("no answer")
		}
	})
	return s.policy, s.policyErr
}

// policyEnviron is environ for the policy probe: without the variables that
// change the policy answer (PSExecutionPolicyPreference), choose modules
// (PSModulePath, set to the system's modules only; PSModuleAnalysisCachePath)
// or load code into the .NET runtime (profilers: COR_*, CORECLR_*; runtime
// settings and startup hooks: COMPLUS_*, DOTNET_*; an AppDomain manager
// assembly loaded into every AppDomain: APPDOMAIN_MANAGER_ASM and _TYPE, any
// APPDOMAIN* name; DEVPATH, a folder the .NET Framework searches for
// assemblies first when the machine is in developer mode).
func policyEnviron(environ []string, modules string) []string {
	env := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if unsafeForPowerShell(k) {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "PSModulePath="+modules)
}

func unsafeForPowerShell(name string) bool {
	u := strings.ToUpper(name)
	switch u {
	case "PSMODULEPATH", "PSEXECUTIONPOLICYPREFERENCE", "PSMODULEANALYSISCACHEPATH", "DEVPATH":
		return true
	}
	for _, p := range []string{"COR_", "CORECLR_", "COMPLUS_", "DOTNET_", "APPDOMAIN"} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return false
}

// policyBlocksProfiles reports whether an execution policy stops Windows
// PowerShell from running an unsigned profile script.
func policyBlocksProfiles(policy string) bool {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "restricted", "allsigned":
		return true
	}
	return false
}

// temporaryBinary reports why exe cannot be stored in a profile file: it
// lives in the temporary folder or Go's build cache (`go run`).
func temporaryBinary(exe string, environ []string, tempDir string) (string, bool) {
	if exe == "" {
		return "", false
	}
	exe = absPath(exe)
	exes := []string{exe}
	// links and junctions resolved on both sides (filepath.EvalSymlinks does
	// not follow junctions on Windows)
	if r, err := dotfiles.RealPath(exe, nil); err == nil {
		exes = append(exes, r)
	}
	var dirs []string
	if tempDir != "" {
		dirs = append(dirs, tempDir)
	}
	if v, ok := lookupEnv(environ, "GOTMPDIR"); ok && v != "" {
		dirs = append(dirs, v)
	}
	if v, ok := lookupEnv(environ, "GOCACHE"); ok && v != "" {
		dirs = append(dirs, v)
	} else if c, err := os.UserCacheDir(); err == nil {
		dirs = append(dirs, filepath.Join(c, "go-build"))
	}
	for _, d := range dirs {
		d = absPath(d)
		ds := []string{d}
		if real, err := dotfiles.RealPath(d, nil); err == nil {
			ds = append(ds, real)
		}
		for _, e := range exes {
			for _, dd := range ds {
				if within(e, dd) {
					return d, true
				}
			}
		}
	}
	return "", false
}
