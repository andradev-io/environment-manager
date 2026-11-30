package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// lineSecret stands in for prompt.SecretReader (its echo control needs a
// real terminal): one line through the given Reader, or a refusal.
type lineSecret struct {
	in     *prompt.Reader
	refuse error
}

func (s *lineSecret) ReadSecret(ctx context.Context, text string) (string, error) {
	if s.refuse != nil {
		return "", s.refuse
	}
	line, err := s.in.ReadLine(ctx)
	if errors.Is(err, io.EOF) {
		return "", prompt.ErrEndOfInput
	}
	return line, err
}

// The questions and the hidden answer share Options.Input: every answer
// lands where it belongs, none is lost or read twice, and what follows the
// last answer is left for a child.
func TestHiddenInputSharesTheReader(t *testing.T) {
	var got []string
	step := &fakeStep{id: IDProfiles, status: Status{State: StateTodo}, prepare: func(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error) {
		name, err := ask.Input(ctx, Question{ID: "a.name", Text: "Name"}, "", nil)
		if err != nil {
			return nil, err
		}
		key, err := ask.Secret(ctx, Question{ID: "a.key", Text: "Key"})
		if err != nil {
			return nil, err
		}
		k, err := ask.Choose(ctx, Question{ID: "a.menu", Text: "Menu"}, []Choice{{Key: "1", Label: "one"}, {Key: "d", Label: "done"}})
		if err != nil {
			return nil, err
		}
		got = append(got, name, key, k)
		return nil, nil
	}}
	tr := newTestRun(t, step)
	tr.opts.Input = prompt.NewReader(tr.stdinR)
	tr.opts.Secret = &lineSecret{in: tr.opts.Input}
	tr.input("dev\ncfs_THE_KEY_123\nd\nleft for a child\n")
	tr.stdinW.Close()
	tr.run()
	if strings.Join(got, "|") != "dev|cfs_THE_KEY_123|d" {
		t.Fatalf("answers %q\n%s", got, tr.stderr.String())
	}
	if strings.Contains(tr.stderr.String(), "cfs_THE_KEY_123") {
		t.Errorf("the hidden answer was printed:\n%s", tr.stderr.String())
	}
	rest, _ := io.ReadAll(tr.stdinR)
	if string(rest) != "left for a child\n" {
		t.Errorf("left on stdin: %q", rest)
	}
}

// A line reader of another file than stdin is a programming error: refused
// before anything is read.
func TestInputMustReadStdin(t *testing.T) {
	tr := newTestRun(t, todo(IDHook, simpleOp(false)))
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	tr.opts.Input = prompt.NewReader(r)
	_, err = Run(context.Background(), tr.opts)
	if code := exitcode.Code(err); code != exitcode.Failed || !strings.Contains(err.Error(), "internal error") {
		t.Errorf("exit %d: %v", code, err)
	}
	if strings.Contains(tr.stderr.String(), "Continue?") {
		t.Error("a question was asked")
	}
}

// Where input cannot be hidden, the hidden question needs a person: nothing
// is read (the next line is still there for the next question) and the
// reason says why; no hidden reader at all is the same.
func TestHiddenInputImpossibleNeedsAPerson(t *testing.T) {
	for _, sec := range []SecretReader{nil, &lineSecret{refuse: fmt.Errorf("%w: mintty and Git Bash do not let a program turn off echo", prompt.ErrCannotHide)}} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		w.WriteString("next\n")
		w.Close()
		rd := prompt.NewReader(r)
		var out safeBuffer
		ask := NewTerminalAsker(rd, &out, sec)
		_, err = ask.Secret(context.Background(), Question{ID: "k", Text: "API key"})
		var pn *PersonNeeded
		if !errors.As(err, &pn) {
			t.Fatalf("%v", err)
		}
		if sec != nil && !strings.Contains(pn.Reason, "mintty") {
			t.Errorf("reason %q", pn.Reason)
		}
		if line, err := rd.ReadLine(context.Background()); err != nil || line != "next" {
			t.Errorf("the refused hidden question read input: %q %v", line, err)
		}
		r.Close()
	}
}

// End of input at a hidden question quits, like any question.
func TestHiddenInputEndOfInputQuits(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	w.Close()
	rd := prompt.NewReader(r)
	ask := NewTerminalAsker(rd, io.Discard, &lineSecret{in: rd})
	if _, err := ask.Secret(context.Background(), Question{ID: "k", Text: "API key"}); !errors.Is(err, ErrQuit) {
		t.Errorf("%v", err)
	}
}

// A hidden answer that may have been cut is never the answer: the question
// is skipped (the offer is dropped), and the error holds no value.
func TestHiddenInputTooLongIsSkipped(t *testing.T) {
	ask := NewTerminalAsker(prompt.NewReader(nil), io.Discard, &lineSecret{refuse: prompt.ErrLineTooLong})
	_, err := ask.Secret(context.Background(), Question{ID: "k", Text: "API key"})
	if !errors.Is(err, ErrSkip) || errors.Is(err, ErrQuit) || !strings.Contains(err.Error(), "too long") {
		t.Errorf("%v", err)
	}
}

// Notes reach the person, escaped; askers without a terminal have none.
func TestTerminalAskerNote(t *testing.T) {
	var out safeBuffer
	ask := NewTerminalAsker(prompt.NewReader(nil), &out, nil)
	n, ok := ask.(Noter)
	if !ok {
		t.Fatal("the terminal asker cannot show notes")
	}
	n.Note("profile x\x1b[2J was refused")
	if got := out.String(); got != "  profile x\\x1b[2J was refused\n" {
		t.Errorf("%q", got)
	}
	if _, ok := NewFlagAsker(nil, true).(Noter); ok {
		t.Error("the --plan asker shows notes")
	}
}
