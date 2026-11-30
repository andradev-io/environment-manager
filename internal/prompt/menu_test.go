package prompt

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// scripted returns a Prompter that reads the given input from a pipe and
// writes to a buffer.
func scripted(t *testing.T, input string) (*Prompter, *bytes.Buffer) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	go func() {
		w.WriteString(input)
		w.Close()
	}()
	var out bytes.Buffer
	return &Prompter{In: NewReader(r), Out: &out}, &out
}

func TestConfirmAcceptsOnlyYes(t *testing.T) {
	cases := []struct {
		in   string
		want bool
		err  error
	}{
		{"y\n", true, nil},
		{"YES\n", true, nil},
		{"  yes  \n", true, nil},
		{"\n", false, nil},
		{"n\n", false, nil},
		{"yess\n", false, nil},
		{"ye\n", false, nil},
		{"q\n", false, ErrQuit},
		{"", false, ErrEndOfInput},
		{"y", false, ErrEndOfInput}, // a "y" without newline then end of input is not a yes
	}
	for _, c := range cases {
		p, _ := scripted(t, c.in)
		got, err := p.Confirm(context.Background(), "Continue?")
		if got != c.want || !errors.Is(err, c.err) || (c.err == nil && err != nil) {
			t.Errorf("Confirm(%q) = %v, %v; want %v, %v", c.in, got, err, c.want, c.err)
		}
	}
}

func TestConfirmEscapesText(t *testing.T) {
	p, out := scripted(t, "n\n")
	p.Confirm(context.Background(), "Link \x1b[31mred")
	if strings.Contains(out.String(), "\x1b") || !strings.Contains(out.String(), `\x1b[31mred [y/N]`) {
		t.Fatalf("printed %q", out.String())
	}
}

var opts = []Option{{"1", "clone a repository"}, {"2", "use a folder"}, {"s", "skip"}}

func TestChoose(t *testing.T) {
	p, out := scripted(t, "x\n1\n")
	k, err := p.Choose(context.Background(), "Dotfiles", opts)
	if err != nil || k != "1" {
		t.Fatalf("Choose = %q, %v", k, err)
	}
	if !strings.Contains(out.String(), "1) clone a repository   2) use a folder   s) skip   q) quit") {
		t.Fatalf("menu: %q", out.String())
	}
	if strings.Count(out.String(), "not a choice") != 1 || strings.Contains(out.String(), "x\n") {
		t.Fatalf("re-ask: %q", out.String())
	}
}

func TestChooseCaseAndQuitAndTries(t *testing.T) {
	p, _ := scripted(t, "S\n")
	if k, err := p.Choose(context.Background(), "", opts); k != "s" || err != nil {
		t.Fatalf("got %q %v", k, err)
	}
	p, _ = scripted(t, "q\n")
	if _, err := p.Choose(context.Background(), "", opts); !errors.Is(err, ErrQuit) {
		t.Fatalf("q: %v", err)
	}
	p, _ = scripted(t, "\n9\nyes\n1\n")
	if _, err := p.Choose(context.Background(), "", opts); !errors.Is(err, ErrTooManyTries) {
		t.Fatalf("three wrong: %v", err)
	}
	p, _ = scripted(t, "")
	if _, err := p.Choose(context.Background(), "", opts); !errors.Is(err, ErrEndOfInput) {
		t.Fatalf("eof: %v", err)
	}
}

func TestChooseRejectsBadOptions(t *testing.T) {
	p, _ := scripted(t, "")
	for _, bad := range [][]Option{nil, {{"q", "x"}}, {{"1", "a"}, {"1", "b"}}, {{"", "a"}}, {{"a,b", "x"}}} {
		if _, err := p.Choose(context.Background(), "", bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestChooseMany(t *testing.T) {
	shells := []Option{{"1", "PowerShell"}, {"2", "Git Bash"}, {"3", "zsh"}}
	p, _ := scripted(t, "3, 1 3\n")
	ks, err := p.ChooseMany(context.Background(), "Which shells?", shells)
	if err != nil || strings.Join(ks, ",") != "1,3" {
		t.Fatalf("got %v %v", ks, err)
	}
	p, _ = scripted(t, "\n1,9\n2\n")
	ks, err = p.ChooseMany(context.Background(), "", shells)
	if err != nil || strings.Join(ks, ",") != "2" {
		t.Fatalf("re-ask: %v %v", ks, err)
	}
	p, _ = scripted(t, "q\n")
	if _, err := p.ChooseMany(context.Background(), "", shells); !errors.Is(err, ErrQuit) {
		t.Fatalf("q: %v", err)
	}
}

func TestInput(t *testing.T) {
	p, _ := scripted(t, "\n")
	if v, err := p.Input(context.Background(), "Folder", `C:\Users\ana\dotfiles`, nil); v != `C:\Users\ana\dotfiles` || err != nil {
		t.Fatalf("default: %q %v", v, err)
	}
	valid := func(s string) error {
		if strings.HasPrefix(s, "sk-") {
			return errors.New("not a valid profile name")
		}
		return nil
	}
	p, out := scripted(t, "sk-secretkey123\ndev\n")
	v, err := p.Input(context.Background(), "Profile name", "", valid)
	if v != "dev" || err != nil {
		t.Fatalf("got %q %v", v, err)
	}
	if strings.Contains(out.String(), "secretkey123") {
		t.Fatalf("the rejected answer was repeated: %q", out.String())
	}
	if !strings.Contains(out.String(), "not a valid profile name") {
		t.Fatalf("no error shown: %q", out.String())
	}
	p, _ = scripted(t, "a\x1bb\n\n\n")
	if _, err := p.Input(context.Background(), "Name", "", func(s string) error {
		if s == "" {
			return errors.New("required")
		}
		return nil
	}); !errors.Is(err, ErrTooManyTries) {
		t.Fatalf("control chars and empties: %v", err)
	}
	p, _ = scripted(t, "")
	if _, err := p.Input(context.Background(), "Name", "default", nil); !errors.Is(err, ErrEndOfInput) {
		t.Fatalf("eof must not give the default: %v", err)
	}
	p, _ = scripted(t, "q\n")
	if v, err := p.Input(context.Background(), "Name", "", nil); v != "q" || err != nil {
		t.Fatalf("q is a real answer at Input: %q %v", v, err)
	}
}

func TestQuestionHonoursCancel(t *testing.T) {
	r, w, _ := os.Pipe()
	defer r.Close()
	defer w.Close()
	p := &Prompter{In: NewReader(r), Out: &bytes.Buffer{}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, err := p.Confirm(ctx, "Continue?"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
