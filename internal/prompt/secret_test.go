package prompt

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTerm stands in for the terminal's echo setting.
type fakeTerm struct {
	mu       sync.Mutex
	hidden   bool
	hides    int
	restores int
	hideErr  error
}

func (ft *fakeTerm) hide(*os.File) (func() error, error) {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	if ft.hideErr != nil {
		return nil, ft.hideErr
	}
	ft.hidden = true
	ft.hides++
	return func() error {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		ft.hidden = false
		ft.restores++
		return nil
	}, nil
}

func (ft *fakeTerm) state() (hidden bool, hides, restores int) {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	return ft.hidden, ft.hides, ft.restores
}

// lockedBuffer is an io.Writer safe for the prompt goroutine and the test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type secretFixture struct {
	sr   *SecretReader
	term *fakeTerm
	out  *lockedBuffer
	sigs chan os.Signal // what the reader subscribed with
	r, w *os.File
	mu   sync.Mutex
	subs []chan<- os.Signal
}

// newSecretFixture: a SecretReader on a pipe whose "terminal" is fake, with
// the signal subscription captured instead of the process's.
func newSecretFixture(t *testing.T) *secretFixture {
	t.Helper()
	r, w := pipe(t)
	fx := &secretFixture{term: &fakeTerm{}, out: &lockedBuffer{}, r: r, w: w}
	fx.sr = NewSecretReader(NewReader(r), fx.out)
	fx.sr.check = func(*os.File) error { return nil }
	fx.sr.hide = fx.term.hide
	fx.sr.notify = func(c chan<- os.Signal) {
		fx.mu.Lock()
		fx.subs = append(fx.subs, c)
		fx.mu.Unlock()
	}
	fx.sr.stop = func(c chan<- os.Signal) {
		fx.mu.Lock()
		defer fx.mu.Unlock()
		for i, s := range fx.subs {
			if s == c {
				fx.subs = append(fx.subs[:i], fx.subs[i+1:]...)
				return
			}
		}
	}
	return fx
}

func (fx *secretFixture) signal() {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	for _, c := range fx.subs {
		c <- os.Interrupt
	}
}

func (fx *secretFixture) subscribed() int {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return len(fx.subs)
}

type secretResult struct {
	v   string
	err error
}

func (fx *secretFixture) start(ctx context.Context, text string) chan secretResult {
	done := make(chan secretResult, 1)
	go func() {
		v, err := fx.sr.ReadSecret(ctx, text)
		done <- secretResult{v, err}
	}()
	return done
}

// waitHidden waits until the read is running with echo off.
func (fx *secretFixture) waitHidden(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if hidden, _, _ := fx.term.state(); hidden && strings.Contains(fx.out.String(), "(input hidden): ") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the read never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func wait(t *testing.T, done chan secretResult) secretResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("ReadSecret did not return")
		return secretResult{}
	}
}

// After every way out: echo on, exactly one restore per hide, no signal
// subscription left.
func (fx *secretFixture) assertRestored(t *testing.T) {
	t.Helper()
	hidden, hides, restores := fx.term.state()
	if hidden || hides != restores {
		t.Fatalf("echo not restored: hidden=%v hides=%d restores=%d", hidden, hides, restores)
	}
	if n := fx.subscribed(); n != 0 {
		t.Fatalf("%d signal subscriptions left", n)
	}
}

func TestSecretReadsOneLineHidden(t *testing.T) {
	fx := newSecretFixture(t)
	fx.sr.Indent = "  "
	fx.w.WriteString("s3cret value\r\n")
	v, err := fx.sr.ReadSecret(context.Background(), "API key")
	if err != nil || v != "s3cret value" {
		t.Fatalf("ReadSecret = %q, %v", v, err)
	}
	if got := fx.out.String(); got != "  API key (input hidden): \n" {
		t.Fatalf("out %q", got)
	}
	fx.assertRestored(t)
	if _, hides, _ := fx.term.state(); hides != 1 {
		t.Fatalf("hides %d", hides)
	}
}

// The shared Reader's contract holds: the line after the answer is left for
// the next question or for a child process.
func TestSecretLeavesTheNextLineForAChild(t *testing.T) {
	fx := newSecretFixture(t)
	fx.w.WriteString("key\nfor the child\n")
	if v, err := fx.sr.ReadSecret(context.Background(), "API key"); v != "key" || err != nil {
		t.Fatalf("%q %v", v, err)
	}
	if fx.sr.In.Pending() {
		t.Fatal("a read is pending after the answer")
	}
	fx.w.Close()
	if got := childReads(t, fx.r); got != `child got "for the child" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}

// One Reader for line questions and hidden input.
func TestSecretSharesTheReaderWithQuestions(t *testing.T) {
	fx := newSecretFixture(t)
	fx.w.WriteString("dev\nkey\ny\n")
	p := &Prompter{In: fx.sr.In, Out: fx.out}
	if v, err := p.Input(context.Background(), "Profile", "", nil); v != "dev" || err != nil {
		t.Fatalf("input %q %v", v, err)
	}
	if v, err := fx.sr.ReadSecret(context.Background(), "API key"); v != "key" || err != nil {
		t.Fatalf("secret %q %v", v, err)
	}
	if ok, err := p.Confirm(context.Background(), "Save?"); !ok || err != nil {
		t.Fatalf("confirm %v %v", ok, err)
	}
	if strings.Contains(fx.out.String(), "key\n") {
		t.Fatalf("value printed: %q", fx.out.String())
	}
}

func TestSecretCancelRestores(t *testing.T) {
	fx := newSecretFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := fx.start(ctx, "API key")
	fx.waitHidden(t)
	cancel()
	r := wait(t, done)
	if !errors.Is(r.err, context.Canceled) || r.v != "" {
		t.Fatalf("%q %v", r.v, r.err)
	}
	fx.assertRestored(t)
	if fx.sr.In.Pending() {
		t.Fatal("read pending after the cancel")
	}
}

func TestSecretCtrlCRestores(t *testing.T) {
	fx := newSecretFixture(t)
	done := fx.start(context.Background(), "API key")
	fx.waitHidden(t)
	fx.w.WriteString("half")
	time.Sleep(20 * time.Millisecond)
	fx.signal()
	r := wait(t, done)
	if !errors.Is(r.err, ErrInterrupted) || !errors.Is(r.err, context.Canceled) || r.v != "" {
		t.Fatalf("%q %v", r.v, r.err)
	}
	fx.assertRestored(t)
	if strings.Contains(fx.out.String()+r.err.Error(), "half") {
		t.Fatal("typed text shown")
	}
}

// The second Ctrl-C of the wizard exits at once after Options.BeforeExit:
// Restore puts echo back while the read is still running, and ends it.
func TestSecretRestoreHookDuringRead(t *testing.T) {
	fx := newSecretFixture(t)
	done := fx.start(context.Background(), "API key")
	fx.waitHidden(t)
	fx.sr.Restore()
	if hidden, _, _ := fx.term.state(); hidden {
		t.Fatal("Restore did not turn echo on at once")
	}
	fx.sr.Restore() // idempotent
	r := wait(t, done)
	if !errors.Is(r.err, ErrInterrupted) {
		t.Fatalf("%q %v", r.v, r.err)
	}
	fx.assertRestored(t)
	if _, hides, restores := fx.term.state(); hides != 1 || restores != 1 {
		t.Fatalf("hides %d restores %d", hides, restores)
	}
	// Without a running read Restore changes nothing, and the reader works
	// again.
	fx.sr.Restore()
	fx.w.WriteString("next\n")
	if v, err := fx.sr.ReadSecret(context.Background(), "API key"); v != "next" || err != nil {
		t.Fatalf("after Restore: %q %v", v, err)
	}
	fx.assertRestored(t)
}

func TestSecretEndOfInput(t *testing.T) {
	fx := newSecretFixture(t)
	fx.w.WriteString("partial")
	fx.w.Close()
	v, err := fx.sr.ReadSecret(context.Background(), "API key")
	if !errors.Is(err, ErrEndOfInput) || v != "" {
		t.Fatalf("%q %v", v, err)
	}
	fx.assertRestored(t)
}

func TestSecretTooLongSaysNothingOfTheValue(t *testing.T) {
	fx := newSecretFixture(t)
	go func() {
		fx.w.WriteString(strings.Repeat("z", MaxLine+5) + "\n")
	}()
	v, err := fx.sr.ReadSecret(context.Background(), "API key")
	if !errors.Is(err, ErrLineTooLong) || v != "" || strings.Contains(err.Error(), "zzz") {
		t.Fatalf("%q %v", v, err)
	}
	fx.assertRestored(t)
}

// Where echo cannot be turned off nothing is printed and nothing is read: the
// line stays for whoever reads next. Never visible input instead.
func TestSecretRefusesWithoutHiding(t *testing.T) {
	for name, set := range map[string]func(fx *secretFixture){
		"check": func(fx *secretFixture) { fx.sr.check = CanHide }, // a pipe
		"hide":  func(fx *secretFixture) { fx.term.hideErr = errors.New("ioctl failed") },
	} {
		t.Run(name, func(t *testing.T) {
			fx := newSecretFixture(t)
			set(fx)
			fx.w.WriteString("must stay\n")
			v, err := fx.sr.ReadSecret(context.Background(), "API key")
			if !errors.Is(err, ErrCannotHide) || v != "" {
				t.Fatalf("%q %v", v, err)
			}
			if out := fx.out.String(); out != "" {
				t.Fatalf("printed %q", out)
			}
			fx.assertRestored(t)
			fx.w.Close()
			if got := childReads(t, fx.r); got != `child got "must stay" err=<nil>` {
				t.Fatalf("child: %s", got)
			}
		})
	}
}

func TestSecretPromptTextIsEscaped(t *testing.T) {
	fx := newSecretFixture(t)
	fx.w.WriteString("k\n")
	if _, err := fx.sr.ReadSecret(context.Background(), "key\x1b[2J for app"); err != nil {
		t.Fatal(err)
	}
	if got := fx.out.String(); got != `key\x1b[2J for app (input hidden): `+"\n" {
		t.Fatalf("out %q", got)
	}
}

func TestSecretCancelledBeforeReadsNothing(t *testing.T) {
	fx := newSecretFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fx.sr.ReadSecret(ctx, "API key"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, hides, _ := fx.term.state(); hides != 0 || fx.out.String() != "" {
		t.Fatal("echo touched or prompt printed")
	}
}

func TestSecretNilAndBusy(t *testing.T) {
	var nilReader *SecretReader
	if _, err := nilReader.ReadSecret(context.Background(), "x"); !errors.Is(err, ErrCannotHide) {
		t.Fatal(err)
	}
	nilReader.Restore()
	fx := newSecretFixture(t)
	done := fx.start(context.Background(), "API key")
	fx.waitHidden(t)
	if _, err := fx.sr.ReadSecret(context.Background(), "again"); !errors.Is(err, errSecretBusy) {
		t.Fatalf("second read: %v", err)
	}
	fx.w.WriteString("k\n")
	if r := wait(t, done); r.v != "k" || r.err != nil {
		t.Fatalf("%q %v", r.v, r.err)
	}
	fx.assertRestored(t)
}

func TestCanHideRefusesAPipeAndNil(t *testing.T) {
	r, _ := pipe(t)
	for _, f := range []*os.File{r, nil} {
		if err := CanHide(f); !errors.Is(err, ErrCannotHide) {
			t.Fatalf("CanHide = %v", err)
		}
	}
}
