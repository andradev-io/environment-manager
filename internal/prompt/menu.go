package prompt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

var (
	// ErrQuit: the person typed q (or quit) at a confirmation or a menu.
	ErrQuit = errors.New("quit")
	// ErrEndOfInput: input ended (Ctrl-D, Ctrl-Z, a closed pipe) at a
	// question. It is never read as yes or as a default.
	ErrEndOfInput = errors.New("end of input")
	// ErrTooManyTries: MaxTries invalid answers in a row.
	ErrTooManyTries = errors.New("too many invalid answers")
)

// DefaultMaxTries is the number of invalid answers after which a question
// gives up with ErrTooManyTries.
const DefaultMaxTries = 3

// QuitKey is the menu key that always means "quit"; options may not use it,
// nor the word "quit".
const QuitKey = "q"

// Option is one menu entry: the key typed and its label.
type Option struct{ Key, Label string }

// Prompter asks questions on Out and reads answers from In. Out is the
// terminal (stderr in envmgr, never stdout). Caller text is escaped with
// Printable before it is printed.
type Prompter struct {
	In       *Reader
	Out      io.Writer
	MaxTries int // 0 = DefaultMaxTries
}

func (p *Prompter) tries() int {
	if p.MaxTries > 0 {
		return p.MaxTries
	}
	return DefaultMaxTries
}

func (p *Prompter) printf(format string, a ...any) { _, _ = fmt.Fprintf(p.Out, format, a...) }

// read reads one answer and maps end of input to ErrEndOfInput. A cancelled
// ctx gives ctx.Err().
func (p *Prompter) read(ctx context.Context) (string, error) {
	line, err := p.In.ReadLine(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			p.printf("\n")
			return "", ctxErr
		}
		if errors.Is(err, io.EOF) {
			p.printf("\n")
			return "", ErrEndOfInput
		}
		if errors.Is(err, ErrLineTooLong) {
			return "", err
		}
		return "", err
	}
	return line, nil
}

func isQuit(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return s == QuitKey || s == "quit"
}

// Confirm asks a yes/no question. Only "y" or "yes" (any case) is yes;
// anything else, an empty answer included, is no. "q" quits.
func (p *Prompter) Confirm(ctx context.Context, text string) (bool, error) {
	p.printf("  %s [y/N] ", Printable(text))
	line, err := p.read(ctx)
	if errors.Is(err, ErrLineTooLong) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	a := strings.ToLower(strings.TrimSpace(line))
	switch {
	case a == "y" || a == "yes":
		return true, nil
	case isQuit(a):
		return false, ErrQuit
	default:
		return false, nil
	}
}

// CheckOptions reports a menu that cannot be asked: no option, an empty or
// duplicate key, a key holding a separator (comma, space, tab) or an
// unprintable character, or a key that is a quit word ("q", "quit"), which
// would always quit and so could never be chosen. Such a menu is a
// programming error; Choose and ChooseMany return this error.
func CheckOptions(opts []Option) error { return checkOptions(opts) }

func checkOptions(opts []Option) error {
	if len(opts) == 0 {
		return errors.New("prompt: a menu needs at least one option")
	}
	seen := map[string]bool{}
	for _, o := range opts {
		k := strings.ToLower(strings.TrimSpace(o.Key))
		if k == "" || isQuit(k) || strings.ContainsAny(k, ", \t") || hasUnprintable(k) {
			return fmt.Errorf("prompt: invalid menu key %q", o.Key)
		}
		if seen[k] {
			return fmt.Errorf("prompt: duplicate menu key %q", o.Key)
		}
		seen[k] = true
	}
	return nil
}

func (p *Prompter) printMenu(text string, opts []Option, many bool) {
	if text != "" {
		p.printf("  %s\n", Printable(text))
	}
	parts := make([]string, 0, len(opts)+1)
	for _, o := range opts {
		parts = append(parts, Printable(o.Key)+") "+Printable(o.Label))
	}
	parts = append(parts, QuitKey+") quit")
	p.printf("  %s\n", strings.Join(parts, "   "))
	if many {
		p.printf("  (one or more, separated by commas, e.g. %s)\n", exampleKeys(opts))
	}
}

func exampleKeys(opts []Option) string {
	if len(opts) == 1 {
		return Printable(opts[0].Key)
	}
	return Printable(opts[0].Key) + "," + Printable(opts[1].Key)
}

func keyList(opts []Option) string {
	ks := make([]string, 0, len(opts)+1)
	for _, o := range opts {
		ks = append(ks, Printable(o.Key))
	}
	ks = append(ks, QuitKey)
	return strings.Join(ks, ", ")
}

func findKey(opts []Option, s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, o := range opts {
		if strings.ToLower(strings.TrimSpace(o.Key)) == s {
			return o.Key, true
		}
	}
	return "", false
}

// Choose shows a numbered menu and returns the key of the chosen option.
// "q" quits; anything else that is not a key is asked again, up to MaxTries.
// The invalid answer is not repeated back.
func (p *Prompter) Choose(ctx context.Context, text string, opts []Option) (string, error) {
	if err := checkOptions(opts); err != nil {
		return "", err
	}
	p.printMenu(text, opts, false)
	for i := 0; i < p.tries(); i++ {
		p.printf("> ")
		line, err := p.read(ctx)
		if err != nil && !errors.Is(err, ErrLineTooLong) {
			return "", err
		}
		if err == nil {
			if isQuit(line) {
				return "", ErrQuit
			}
			if k, ok := findKey(opts, line); ok {
				return k, nil
			}
		}
		p.printf("  not a choice; type one of: %s\n", keyList(opts))
	}
	return "", ErrTooManyTries
}

// ChooseMany shows a menu and returns the chosen keys, in menu order, each
// once. Keys are separated by commas or spaces. "q" quits; an empty answer or
// an unknown key is asked again, up to MaxTries.
func (p *Prompter) ChooseMany(ctx context.Context, text string, opts []Option) ([]string, error) {
	if err := checkOptions(opts); err != nil {
		return nil, err
	}
	p.printMenu(text, opts, true)
	for i := 0; i < p.tries(); i++ {
		p.printf("> ")
		line, err := p.read(ctx)
		if err != nil && !errors.Is(err, ErrLineTooLong) {
			return nil, err
		}
		if err == nil {
			if isQuit(line) {
				return nil, ErrQuit
			}
			if keys, ok := parseMany(opts, line); ok {
				return keys, nil
			}
		}
		p.printf("  not a choice; type one or more of: %s\n", keyList(opts))
	}
	return nil, ErrTooManyTries
}

func parseMany(opts []Option, line string) ([]string, bool) {
	fields := strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	if len(fields) == 0 {
		return nil, false
	}
	chosen := map[string]bool{}
	for _, f := range fields {
		k, ok := findKey(opts, f)
		if !ok {
			return nil, false
		}
		chosen[k] = true
	}
	out := make([]string, 0, len(chosen))
	for _, o := range opts {
		if chosen[o.Key] {
			out = append(out, o.Key)
		}
	}
	return out, true
}

// Input asks for one line of text. An empty answer gives def when def is not
// empty. The answer must be valid UTF-8 without control characters, and pass
// valid (when not nil); otherwise the error of valid is shown (never the
// answer itself) and the question is asked again, up to MaxTries. Input has
// no quit key ("q" may be a real answer); end of input quits.
func (p *Prompter) Input(ctx context.Context, text, def string, valid func(string) error) (string, error) {
	for i := 0; i < p.tries(); i++ {
		if def != "" {
			p.printf("  %s [%s]: ", Printable(text), Printable(def))
		} else {
			p.printf("  %s: ", Printable(text))
		}
		line, err := p.read(ctx)
		if errors.Is(err, ErrLineTooLong) {
			p.printf("  %s\n", ErrLineTooLong.Error())
			continue
		}
		if err != nil {
			return "", err
		}
		ans := strings.TrimSpace(line)
		if ans == "" {
			ans = def
		}
		if !utf8.ValidString(ans) || hasUnprintable(ans) {
			p.printf("  the answer holds characters that cannot be used here\n")
			continue
		}
		if valid != nil {
			if verr := valid(ans); verr != nil {
				p.printf("  %s\n", Printable(verr.Error()))
				continue
			}
		}
		return ans, nil
	}
	return "", ErrTooManyTries
}
