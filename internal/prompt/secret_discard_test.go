package prompt

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// Text typed before the hidden prompt appeared is discarded, after echo is
// off and before the prompt is printed: what the shared Reader kept and what
// the terminal queued. The person is told; the answer typed after the prompt
// is the one returned.
func TestSecretDiscardsWhatWasTypedBefore(t *testing.T) {
	fx := newSecretFixture(t)
	fx.sr.In.held = []byte("stray") // kept by the Reader after a cancelled read
	var hiddenAtDiscard bool
	var outAtDiscard string
	calls := 0
	fx.sr.discard = func(*os.File) (int, error) {
		calls++
		hiddenAtDiscard, _, _ = fx.term.state()
		outAtDiscard = fx.out.String()
		return 7, nil
	}
	fx.w.WriteString("real-key\n")
	v, err := fx.sr.ReadSecret(context.Background(), "API key")
	if err != nil || v != "real-key" {
		t.Fatalf("%q %v", v, err)
	}
	if calls != 1 || !hiddenAtDiscard || outAtDiscard != "" {
		t.Errorf("discard: calls %d, echo off %v, printed before %q", calls, hiddenAtDiscard, outAtDiscard)
	}
	if !strings.Contains(fx.out.String(), "discarded") || strings.Contains(fx.out.String(), "stray") {
		t.Errorf("out %q", fx.out.String())
	}
	fx.assertRestored(t)
}

// Nothing pending: no note, and an ordinary question keeps its typed-ahead
// answers (only the hidden prompt discards).
func TestSecretNoteOnlyWhenSomethingWasDiscarded(t *testing.T) {
	fx := newSecretFixture(t)
	fx.sr.discard = func(*os.File) (int, error) { return 0, nil }
	fx.w.WriteString("dev\nkey\n")
	p := &Prompter{In: fx.sr.In, Out: fx.out}
	if v, err := p.Input(context.Background(), "Profile", "", nil); v != "dev" || err != nil {
		t.Fatalf("%q %v", v, err)
	}
	if v, err := fx.sr.ReadSecret(context.Background(), "API key"); v != "key" || err != nil {
		t.Fatalf("%q %v", v, err)
	}
	if strings.Contains(fx.out.String(), "discarded") {
		t.Errorf("out %q", fx.out.String())
	}
}

// The real discard leaves a pipe alone (a pipe cannot hide input; the
// reader refuses it before that, and tests use pipes with a fake terminal).
func TestDiscardInputLeavesAPipe(t *testing.T) {
	r, w := pipe(t)
	w.WriteString("kept\n")
	if n, err := discardInput(r); n != 0 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	line, err := NewReader(r).ReadLine(context.Background())
	if line != "kept" || err != nil {
		t.Fatalf("%q %v", line, err)
	}
}

// A hidden answer at or above the terminal's line limit may have been cut by
// the terminal: refused, and the error never holds the value.
func TestSecretRefusesALineThatMayHaveBeenCut(t *testing.T) {
	fx := newSecretFixture(t)
	long := strings.Repeat("k", hiddenLineLimit)
	// More than a pipe buffer: written while the reads run.
	go fx.w.WriteString(long + "\n" + strings.Repeat("j", hiddenLineLimit-1) + "\n")
	v, err := fx.sr.ReadSecret(context.Background(), "API key")
	if !errors.Is(err, ErrLineTooLong) || v != "" || strings.Contains(err.Error(), "kkkk") {
		t.Fatalf("%d bytes, %v", len(v), err)
	}
	fx.assertRestored(t)
	v, err = fx.sr.ReadSecret(context.Background(), "API key")
	if err != nil || len(v) != hiddenLineLimit-1 {
		t.Fatalf("%d bytes, %v", len(v), err)
	}
}

// A read still pending from a cancel (Windows console) would take the
// typed key with echo on: the hidden prompt refuses instead.
func TestSecretRefusesWhileAReadIsPending(t *testing.T) {
	fx := newSecretFixture(t)
	fx.sr.In.inflight = make(chan byteResult, 1)
	defer func() { fx.sr.In.inflight = nil }()
	_, err := fx.sr.ReadSecret(context.Background(), "API key")
	if !errors.Is(err, ErrCannotHide) {
		t.Fatalf("%v", err)
	}
	if fx.out.String() != "" {
		t.Errorf("printed %q", fx.out.String())
	}
}
