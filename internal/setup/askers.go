package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/andradev-io/environment-manager/internal/prompt"
)

// NewTerminalAsker returns the asker of an attended run: every question goes
// to the person at the terminal (prompts on out, which is stderr), whatever
// its Unattended field says. secret reads hidden input; nil makes Secret
// questions need a person.
func NewTerminalAsker(in *prompt.Reader, out io.Writer, secret SecretReader) Asker {
	return &terminalAsker{p: &prompt.Prompter{In: in, Out: out}, secret: secret}
}

type terminalAsker struct {
	p      *prompt.Prompter
	secret SecretReader
}

// mapPromptErr turns prompt errors into the setup ones.
func mapPromptErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, prompt.ErrQuit):
		return ErrQuit
	case errors.Is(err, prompt.ErrEndOfInput):
		return fmt.Errorf("%w (end of input)", ErrQuit)
	case errors.Is(err, prompt.ErrTooManyTries):
		return skipReason(fmt.Sprintf("%d invalid answers", prompt.DefaultMaxTries))
	default:
		return err
	}
}

// skipReason is an ErrSkip whose text is the reason alone: the runner prints
// "skipped: " before it ("skipped: 3 invalid answers", not "skipped:
// skipped: ...").
type skipReason string

func (e skipReason) Error() string { return string(e) }
func (e skipReason) Unwrap() error { return ErrSkip }

func options(c []Choice) []prompt.Option {
	o := make([]prompt.Option, len(c))
	for i, ch := range c {
		o[i] = prompt.Option{Key: ch.Key, Label: ch.Label}
	}
	return o
}

func (a *terminalAsker) Confirm(ctx context.Context, q Question) (bool, error) {
	ok, err := a.p.Confirm(ctx, q.Text)
	return ok, mapPromptErr(err)
}

func (a *terminalAsker) Choose(ctx context.Context, q Question, c []Choice) (string, error) {
	k, err := a.p.Choose(ctx, q.Text, options(c))
	return k, mapPromptErr(err)
}

func (a *terminalAsker) ChooseMany(ctx context.Context, q Question, c []Choice) ([]string, error) {
	ks, err := a.p.ChooseMany(ctx, q.Text, options(c))
	return ks, mapPromptErr(err)
}

func (a *terminalAsker) Input(ctx context.Context, q Question, def string, valid func(string) error) (string, error) {
	v, err := a.p.Input(ctx, q.Text, def, valid)
	return v, mapPromptErr(err)
}

// Secret reads hidden input. Where it cannot be hidden (no hidden reader,
// not a terminal, mintty or Git Bash) nothing is read and the question needs
// a person: it never falls back to visible input. The value is never part of
// an error.
func (a *terminalAsker) Secret(ctx context.Context, q Question) (string, error) {
	if a.secret == nil {
		return "", &PersonNeeded{Reason: "hidden input is not available here: " + q.Text}
	}
	v, err := a.secret.ReadSecret(ctx, q.Text)
	if errors.Is(err, prompt.ErrCannotHide) {
		return "", &PersonNeeded{Reason: err.Error()}
	}
	if errors.Is(err, prompt.ErrLineTooLong) {
		// Cut by the terminal, perhaps: never taken as the answer.
		return "", skipReason("the hidden answer was too long (the terminal may have cut it); nothing was kept")
	}
	if err != nil {
		return "", mapPromptErr(err)
	}
	return v, nil
}

// Note prints one line of information for the person, escaped.
func (a *terminalAsker) Note(text string) {
	fmt.Fprintf(a.p.Out, "  %s\n", prompt.Printable(text))
}

// NewFlagAsker returns the asker of an unattended run (--yes, plan false) or
// of --plan (plan true). Choose, ChooseMany and Input take the answer the
// flags gave for the question's ID and nothing else (no default is taken for
// a person); a question without one needs a person. Confirm under --yes says
// yes only when Question.Unattended is set; under --plan it always needs a
// person. Secret always needs a person: keys never come from a flag.
func NewFlagAsker(answers map[string]string, plan bool) Asker {
	return &flagAsker{answers: answers, plan: plan}
}

type flagAsker struct {
	answers map[string]string
	plan    bool
}

func (a *flagAsker) mode() string {
	if a.plan {
		return "--plan asks nothing"
	}
	return "--yes cannot answer this"
}

func (a *flagAsker) need(q Question) error {
	return &PersonNeeded{Reason: a.mode() + ": " + q.Text}
}

func (a *flagAsker) Confirm(ctx context.Context, q Question) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !a.plan && q.Unattended {
		return true, nil
	}
	return false, a.need(q)
}

func (a *flagAsker) answer(q Question) (string, bool) {
	if a.answers == nil || q.ID == "" {
		return "", false
	}
	v, ok := a.answers[q.ID]
	return v, ok
}

func choiceKey(c []Choice, v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	for _, ch := range c {
		if strings.ToLower(ch.Key) == v {
			return ch.Key, true
		}
	}
	return "", false
}

func (a *flagAsker) Choose(ctx context.Context, q Question, c []Choice) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := prompt.CheckOptions(options(c)); err != nil {
		return "", err // the same programming error the terminal menu reports
	}
	v, ok := a.answer(q)
	if !ok {
		return "", a.need(q)
	}
	k, ok := choiceKey(c, v)
	if !ok {
		return "", fmt.Errorf("the value given for %q is not one of the choices", q.ID)
	}
	return k, nil
}

func (a *flagAsker) ChooseMany(ctx context.Context, q Question, c []Choice) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := prompt.CheckOptions(options(c)); err != nil {
		return nil, err
	}
	v, ok := a.answer(q)
	if !ok {
		return nil, a.need(q)
	}
	chosen := map[string]bool{}
	// The separators of the terminal menu (prompt.ChooseMany).
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		k, ok := choiceKey(c, f)
		if !ok {
			return nil, fmt.Errorf("a value given for %q is not one of the choices", q.ID)
		}
		chosen[k] = true
	}
	if len(chosen) == 0 {
		return nil, fmt.Errorf("no value given for %q", q.ID)
	}
	var out []string
	for _, ch := range c {
		if chosen[ch.Key] {
			out = append(out, ch.Key)
		}
	}
	return out, nil
}

func (a *flagAsker) Input(ctx context.Context, q Question, def string, valid func(string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	v, ok := a.answer(q)
	if !ok {
		return "", a.need(q)
	}
	if valid != nil {
		if err := valid(v); err != nil {
			return "", fmt.Errorf("the value given for %q: %w", q.ID, err)
		}
	}
	return v, nil
}

func (a *flagAsker) Secret(ctx context.Context, q Question) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", &PersonNeeded{Reason: "hidden input needs a person at a terminal: " + q.Text}
}
