package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// safeBuffer is a bytes.Buffer safe for the signal goroutine and the step.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeStep is a scripted step. Counters are read after Run returns.
type fakeStep struct {
	id       ID
	title    string
	after    []ID
	status   Status
	detect   func(ctx context.Context, env *Env) (Status, error)
	prepare  func(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error)
	op       *fakeOp // returned by Prepare when prepare is nil
	programs []string

	mu       sync.Mutex
	detects  int
	prepares int
}

func (f *fakeStep) ID() ID      { return f.id }
func (f *fakeStep) After() []ID { return f.after }
func (f *fakeStep) Title() string {
	if f.title != "" {
		return f.title
	}
	return "Step " + string(f.id)
}

func (f *fakeStep) Detect(ctx context.Context, env *Env) (Status, error) {
	f.mu.Lock()
	f.detects++
	f.mu.Unlock()
	if f.detect != nil {
		return f.detect(ctx, env)
	}
	return f.status, nil
}

func (f *fakeStep) Prepare(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error) {
	f.mu.Lock()
	f.prepares++
	f.mu.Unlock()
	if f.prepare != nil {
		return f.prepare(ctx, env, st, ask)
	}
	if f.op == nil {
		return nil, nil
	}
	return f.op, nil
}

// programUserStep adds ProgramUser to a fakeStep.
type programUserStep struct{ *fakeStep }

func (p programUserStep) Programs() []string { return p.programs }

type fakeOp struct {
	acts  []Action
	q     Question
	run   func(ctx context.Context, term IO) Result
	panic bool // Run must never be called

	mu   sync.Mutex
	runs int
	term IO
}

func (o *fakeOp) Preview() []Action      { return o.acts }
func (o *fakeOp) Confirmation() Question { return o.q }
func (o *fakeOp) Run(ctx context.Context, term IO) Result {
	if o.panic {
		panic("Run called")
	}
	o.mu.Lock()
	o.runs++
	o.term = term
	o.mu.Unlock()
	if o.run != nil {
		return o.run(ctx, term)
	}
	return Result{Outcome: Done, Changed: []string{"something"}}
}

func (o *fakeOp) runCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.runs
}

func todo(id ID, op *fakeOp) *fakeStep {
	return &fakeStep{id: id, status: Status{State: StateTodo, Summary: "to do"}, op: op}
}

func simpleOp(unattended bool) *fakeOp {
	return &fakeOp{
		acts: []Action{{Summary: "write a file", Command: []string{"envmgr", "x"}}},
		q:    Question{ID: "x.confirm", Text: "Continue?", Unattended: unattended},
	}
}

// scriptAsker answers confirmations from a list and records every question.
type scriptAsker struct {
	mu       sync.Mutex
	confirms []any // bool or error, one per Confirm
	asked    []Question
}

func (s *scriptAsker) Confirm(ctx context.Context, q Question) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, q)
	if len(s.confirms) == 0 {
		return false, nil
	}
	a := s.confirms[0]
	s.confirms = s.confirms[1:]
	switch v := a.(type) {
	case bool:
		return v, nil
	case error:
		return false, v
	}
	return false, nil
}
func (s *scriptAsker) Choose(context.Context, Question, []Choice) (string, error) {
	return "", errors.New("not scripted")
}
func (s *scriptAsker) ChooseMany(context.Context, Question, []Choice) ([]string, error) {
	return nil, errors.New("not scripted")
}
func (s *scriptAsker) Input(context.Context, Question, string, func(string) error) (string, error) {
	return "", errors.New("not scripted")
}
func (s *scriptAsker) Secret(context.Context, Question) (string, error) {
	return "", errors.New("not scripted")
}

type testRun struct {
	t      *testing.T
	env    *Env
	home   string // test home
	emHome string // test ENVMGR_HOME
	stdout *safeBuffer
	stderr *safeBuffer
	sigs   chan os.Signal
	exitMu sync.Mutex
	exits  []int
	opts   Options
	stdinW *os.File
	stdinR *os.File
}

// newTestRun builds an attended run on a pipe "terminal" with temp homes.
func newTestRun(t *testing.T, steps ...Step) *testRun {
	t.Helper()
	dir := t.TempDir()
	tr := &testRun{t: t, home: filepath.Join(dir, "home"), emHome: filepath.Join(dir, "envmgr-home"),
		stdout: &safeBuffer{}, stderr: &safeBuffer{}, sigs: make(chan os.Signal, 4)}
	if err := os.MkdirAll(tr.home, 0o700); err != nil {
		t.Fatal(err)
	}
	tr.env = &Env{
		Machine: platform.Machine{OS: "linux", Arch: "amd64"},
		Home:    tr.home,
		Store:   &profile.Store{Dir: tr.emHome},
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	tr.stdinR, tr.stdinW = r, w
	tr.opts = Options{
		Steps:    steps,
		Env:      tr.env,
		In:       r,
		Out:      tr.stdout,
		Err:      tr.stderr,
		Terminal: true,
		Signals:  tr.sigs,
		Exit: func(code int) {
			tr.exitMu.Lock()
			tr.exits = append(tr.exits, code)
			tr.exitMu.Unlock()
		},
	}
	return tr
}

func (tr *testRun) input(s string) {
	if _, err := tr.stdinW.WriteString(s); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *testRun) run() (*Report, int) {
	tr.t.Helper()
	rep, err := Run(context.Background(), tr.opts)
	code := exitcode.Code(err)
	if err != nil && code != exitcode.Refused && err.Error() != "exit code "+strconv.Itoa(code) {
		tr.t.Fatalf("a non-refusal error carries a message main would print: %v", err)
	}
	if rep.Code != code {
		tr.t.Fatalf("report code %d, error code %d", rep.Code, code)
	}
	return rep, code
}

func (tr *testRun) exitCalls() []int {
	tr.exitMu.Lock()
	defer tr.exitMu.Unlock()
	return append([]int(nil), tr.exits...)
}

// snapshot lists every path under dir with its size (nothing is expected to
// change for --plan).
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			lines = append(lines, "ERR "+p)
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		lines = append(lines, rel+" "+info.Mode().String()+" "+info.ModTime().String())
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func entry(t *testing.T, rep *Report, id ID) Entry {
	t.Helper()
	for _, e := range rep.Entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no entry %s", id)
	return Entry{}
}
