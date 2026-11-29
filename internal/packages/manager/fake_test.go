package manager

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// fakeRunner answers queries from a script, in order, and records them. It
// fails the test if Attach is called: queries never start an installer.
type fakeRunner struct {
	t       *testing.T
	answers []fakeAnswer
	calls   []proc.Spec
	limits  []time.Duration
}

type fakeAnswer struct {
	res    proc.Result
	stderr string
	err    error
}

func (f *fakeRunner) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	f.calls = append(f.calls, s)
	f.limits = append(f.limits, limit)
	if len(f.answers) == 0 {
		f.t.Fatalf("unexpected query %s %q", s.Path, s.Args)
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	if a.stderr != "" {
		if s.Stderr == nil {
			f.t.Fatalf("%s %q: standard error is not captured", s.Path, s.Args)
		}
		s.Stderr.Write([]byte(a.stderr))
	}
	return a.res, a.err
}

func (f *fakeRunner) Attach(s proc.Spec) (int, error) {
	f.t.Fatalf("Attach called for %s %q: queries never attach", s.Path, s.Args)
	return 0, errors.New("attach")
}

func answer(exit int, stdout string) fakeAnswer {
	return fakeAnswer{res: proc.Result{ExitCode: exit, Stdout: []byte(stdout)}}
}

// answerErr also writes stderr to the query's standard error.
func answerErr(exit int, stdout, stderr string) fakeAnswer {
	a := answer(exit, stdout)
	a.stderr = stderr
	return a
}

func overflow(exit int, stdout string) fakeAnswer {
	return fakeAnswer{res: proc.Result{ExitCode: exit, Stdout: []byte(stdout), Overflow: true}}
}

func runnerError(err error) fakeAnswer { return fakeAnswer{err: err} }

func newRunner(t *testing.T, answers ...fakeAnswer) *fakeRunner {
	return &fakeRunner{t: t, answers: answers}
}

// The query environments of the tests.
const (
	unixDir    = "/tmp/envmgr-query-1"
	windowsDir = `C:\Users\ana\AppData\Local\Temp\envmgr-query-1`
)

var (
	unixEnv        = []string{"PATH=/home/ana/bin:/usr/bin", "HOME=/home/ana", "LANG=de_DE.UTF-8", "LC_MESSAGES=de_DE.UTF-8", "APT_CONFIG=/home/ana/evil.conf"}
	windowsEnvTest = []string{`Path=C:\Windows\System32`, `USERPROFILE=C:\Users\ana`, `ProgramData=C:\ProgramData`}
)

func isWindowsManager(m pkgid.Manager) bool {
	return m == pkgid.Winget || m == pkgid.Scoop || m == pkgid.Choco
}

func testQuery(m pkgid.Manager, r proc.Runner, files platform.Probe) Query {
	if isWindowsManager(m) {
		return Query{Runner: r, Env: append([]string(nil), windowsEnvTest...), Dir: windowsDir, Files: files}
	}
	return Query{Runner: r, Env: append([]string(nil), unixEnv...), Dir: unixDir, Files: files}
}

// fakeProbe answers Stat from a map: true is a folder, false a regular file;
// errs holds errors other than "does not exist". Every other path does not
// exist. ReadDir and ReadFile are never used by the queries.
type fakeProbe struct {
	t     *testing.T
	files map[string]bool
	errs  map[string]error
	stats []string
}

func (p *fakeProbe) Stat(path string) (fs.FileInfo, error) {
	p.stats = append(p.stats, path)
	if err, ok := p.errs[path]; ok {
		return nil, &fs.PathError{Op: "stat", Path: path, Err: err}
	}
	dir, ok := p.files[path]
	if !ok {
		return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
	}
	return fakeInfo{name: path[strings.LastIndexAny(path, `\/`)+1:], dir: dir}, nil
}

func (p *fakeProbe) ReadDir(path string) ([]fs.DirEntry, error) {
	p.t.Fatalf("ReadDir(%s) called", path)
	return nil, errors.New("readdir")
}

func (p *fakeProbe) ReadFile(path string) ([]byte, error) {
	p.t.Fatalf("ReadFile(%s) called", path)
	return nil, errors.New("readfile")
}

type fakeInfo struct {
	name string
	dir  bool
}

func (i fakeInfo) Name() string { return i.name }
func (i fakeInfo) Size() int64  { return 1 }
func (i fakeInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.dir }
func (i fakeInfo) Sys() any           { return nil }
