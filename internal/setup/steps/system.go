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

// executionPolicy returns Windows PowerShell's effective execution policy
// (Get-ExecutionPolicy), read once per run with the system's own
// powershell.exe, without the variables that would change the answer.
func (s *system) executionPolicy(ctx context.Context, environ []string) (string, error) {
	s.policyOnce.Do(func() {
		dir := s.systemDir()
		if dir == "" {
			s.policyErr = errors.New("not Windows")
			return
		}
		if environ == nil {
			environ = os.Environ()
		}
		var env []string
		for _, kv := range environ {
			k, _, _ := strings.Cut(kv, "=")
			if strings.EqualFold(k, "PSExecutionPolicyPreference") || strings.EqualFold(k, "PSModulePath") {
				continue
			}
			env = append(env, kv)
		}
		ps := filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe")
		qctx, cancel := context.WithTimeout(ctx, queryTimeout)
		defer cancel()
		out, err := s.output(qctx, []string{ps, "-NoProfile", "-NonInteractive", "-Command", "Get-ExecutionPolicy"}, env)
		s.policy, s.policyErr = strings.TrimSpace(out), err
		if err == nil && s.policy == "" {
			s.policyErr = errors.New("no answer")
		}
	})
	return s.policy, s.policyErr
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
		if within(exe, d) {
			return d, true
		}
		if real, err := filepath.EvalSymlinks(d); err == nil && within(exe, real) {
			return d, true
		}
	}
	return "", false
}
