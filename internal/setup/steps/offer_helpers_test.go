package steps

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// termRig is the real terminal asker of an attended run over a pipe, with a
// hidden reader that reads through the same prompt.Reader, as the setup
// command wires them. Prompts and notes go to out.
type termRig struct {
	ask    setup.Asker
	out    *safeBuffer
	secret *pipeSecret
	in     *os.File
}

// pipeSecret stands in for prompt.SecretReader (whose echo control needs a
// real terminal): it reads one line through the shared Reader, or refuses
// like ReadSecret does where input cannot be hidden.
type pipeSecret struct {
	in     *prompt.Reader
	refuse error
	asked  []string
}

func (p *pipeSecret) ReadSecret(ctx context.Context, text string) (string, error) {
	p.asked = append(p.asked, text)
	if p.refuse != nil {
		return "", p.refuse
	}
	line, err := p.in.ReadLine(ctx)
	if errors.Is(err, io.EOF) {
		return "", prompt.ErrEndOfInput
	}
	return line, err
}

func (f *fixture) termAsker(input string) *termRig {
	f.t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { r.Close() })
	if _, err := w.WriteString(input); err != nil {
		f.t.Fatal(err)
	}
	w.Close()
	rd := prompt.NewReader(r)
	out := &safeBuffer{}
	sec := &pipeSecret{in: rd}
	return &termRig{ask: setup.NewTerminalAsker(rd, out, sec), out: out, secret: sec, in: r}
}

// failAsker fails the test on any question: --yes and --plan must ask none.
type failAsker struct{ t *testing.T }

func (a failAsker) fail(q setup.Question) error {
	a.t.Errorf("asked %q (%s) where nothing may be asked", q.ID, q.Text)
	return setup.ErrQuit
}
func (a failAsker) Confirm(_ context.Context, q setup.Question) (bool, error) {
	return false, a.fail(q)
}
func (a failAsker) Choose(_ context.Context, q setup.Question, _ []setup.Choice) (string, error) {
	return "", a.fail(q)
}
func (a failAsker) ChooseMany(_ context.Context, q setup.Question, _ []setup.Choice) ([]string, error) {
	return nil, a.fail(q)
}
func (a failAsker) Input(_ context.Context, q setup.Question, _ string, _ func(string) error) (string, error) {
	return "", a.fail(q)
}
func (a failAsker) Secret(_ context.Context, q setup.Question) (string, error) { return "", a.fail(q) }

// useFakeBin points the run's environment at the built fake gopass (and
// nothing else on PATH) with rules; the provider is the real one, so the
// argv it receives is recorded. The interface fake stays for tests that set
// keepInterface.
func (f *fixture) useFakeBin(keepInterface bool, rules ...resolvetest.Rule) *resolvetest.Script {
	f.t.Helper()
	s := fakeBin.Use(f.t, rules...)
	env := withEnv(f.env.Environ, "PATH", fakeBin.BinDir)
	env = withEnv(env, "FAKE_GOPASS_SCRIPT", os.Getenv("FAKE_GOPASS_SCRIPT"))
	f.env.Environ = env
	f.env.Secrets.Environ = env
	if !keepInterface {
		f.env.Secrets.Gopass = nil
	}
	return s
}

// withEnv sets name in environ (every spelling of it removed first; on
// Windows names compare without case).
func withEnv(environ []string, name, value string) []string {
	var out []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if k == name || (runtime.GOOS == "windows" && strings.EqualFold(k, name)) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, name+"="+value)
}

// fakeStdins returns what each run of the fake gopass read on stdin (the
// fake records it; resolvetest.Call does not carry it).
func fakeStdins(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(os.Getenv("FAKE_GOPASS_SCRIPT"))
	if err != nil {
		t.Fatal(err)
	}
	var sc struct {
		Log string `json:"log"`
	}
	if err := json.Unmarshal(b, &sc); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(sc.Log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var out []string
	scan := bufio.NewScanner(file)
	scan.Buffer(make([]byte, 1<<20), 1<<24)
	for scan.Scan() {
		var e struct {
			Stdin string `json:"stdin"`
		}
		if err := json.Unmarshal(scan.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e.Stdin)
	}
	return out
}

// noShow fails when gopass was asked to decrypt anything.
func noShow(t *testing.T, s *resolvetest.Script, where string) {
	t.Helper()
	for _, c := range s.Calls() {
		for _, a := range c.Args {
			if a == "show" {
				t.Errorf("%s ran gopass %v", where, c.Args)
			}
		}
	}
}

// runAttended runs op as an attended run would: stdin is in, output in a
// buffer, holds recorded.
func runAttended(t *testing.T, ctx context.Context, op setup.Operation, in *os.File) (setup.Result, string, *holds) {
	t.Helper()
	var b safeBuffer
	h := &holds{}
	res := op.Run(ctx, setup.IO{In: in, Out: &b, Err: &b, Hold: h.hold})
	return res, b.String(), h
}

type holds struct {
	taken, released int
	reasons         []string
}

func (h *holds) hold(reason string) func() {
	h.taken++
	h.reasons = append(h.reasons, reason)
	return func() { h.released++ }
}

// mustNotContain fails when any of texts holds secret.
func mustNotContain(t *testing.T, secret string, texts ...string) {
	t.Helper()
	for i, s := range texts {
		if strings.Contains(s, secret) {
			t.Errorf("text %d shows %q:\n%s", i, secret, s)
		}
	}
}
