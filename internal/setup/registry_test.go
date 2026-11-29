package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/prompt"
)

func ids(steps []Step) string {
	s := make([]string, len(steps))
	for i, st := range steps {
		s[i] = string(st.ID())
	}
	return strings.Join(s, ",")
}

func st(id ID, after ...ID) Step { return &fakeStep{id: id, after: after} }

func TestRegistryOrder(t *testing.T) {
	r, err := NewRegistry(
		st(IDHook, IDProfiles),
		st(IDLink, IDDotfiles, IDSecrets),
		st(IDSecrets, IDDotfiles, IDPackages), // packages declared, not registered: ignored
		st(IDProfiles, IDLink),
		st(IDDotfiles),
		st(IDCheck),
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(r.Steps()); got != "check,dotfiles,secrets,link,profiles,hook" {
		t.Fatalf("order %s", got)
	}
	// After can override the plan's order.
	r, err = NewRegistry(st(IDDotfiles, IDHook), st(IDHook))
	if err != nil || ids(r.Steps()) != "hook,dotfiles" {
		t.Fatalf("%v %v", err, r)
	}
}

func TestRegistryErrors(t *testing.T) {
	cases := map[string][]Step{
		"undeclared id":    {st("bogus")},
		"undeclared after": {st(IDHook, "bogus")},
		"duplicate":        {st(IDHook), st(IDHook)},
		"self":             {st(IDHook, IDHook)},
		"cycle":            {st(IDHook, IDLink), st(IDLink, IDProfiles), st(IDProfiles, IDHook)},
		"nil":              {nil},
	}
	for name, steps := range cases {
		if _, err := NewRegistry(steps...); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestSelect(t *testing.T) {
	r, _ := NewRegistry(st(IDCheck), st(IDDotfiles), st(IDLink, IDDotfiles), st(IDHook, IDLink))
	all, _ := r.Select(nil, nil)
	if ids(all) != "check,dotfiles,link,hook" {
		t.Fatal(ids(all))
	}
	only, _ := r.Select([]ID{IDHook, IDDotfiles}, nil)
	if ids(only) != "dotfiles,hook" {
		t.Fatal(ids(only))
	}
	skip, _ := r.Select(nil, []ID{IDCheck, IDLink})
	if ids(skip) != "dotfiles,hook" {
		t.Fatal(ids(skip))
	}
	for _, c := range []struct{ only, skip []ID }{
		{[]ID{IDHook}, []ID{IDLink}},
		{[]ID{"bogus"}, nil},
		{[]ID{IDPackages}, nil}, // declared, not registered in phase 3
		{nil, []ID{IDSecrets}},
	} {
		if _, err := r.Select(c.only, c.skip); err == nil {
			t.Errorf("Select(%v, %v) accepted", c.only, c.skip)
		}
	}
}

func TestParseID(t *testing.T) {
	if id, err := ParseID(" Hook "); err != nil || id != IDHook {
		t.Fatal(id, err)
	}
	if _, err := ParseID("hooks"); err == nil {
		t.Fatal("accepted hooks")
	}
	if len(DeclaredIDs()) != 7 {
		t.Fatal(DeclaredIDs())
	}
}

// ---- askers ----

func TestFlagAsker(t *testing.T) {
	ctx := context.Background()
	a := NewFlagAsker(map[string]string{"m": "2", "many": "b,a", "in": "val"}, false)
	var pn *PersonNeeded
	if ok, err := a.Confirm(ctx, Question{Unattended: true}); !ok || err != nil {
		t.Fatal("unattended confirm")
	}
	if ok, err := a.Confirm(ctx, Question{Text: "replace?"}); ok || !errors.As(err, &pn) {
		t.Fatal("person confirm")
	}
	if k, err := a.Choose(ctx, Question{ID: "m"}, []Choice{{"1", "x"}, {"2", "y"}}); k != "2" || err != nil {
		t.Fatal(k, err)
	}
	if _, err := a.Choose(ctx, Question{ID: "none"}, []Choice{{"1", "x"}}); !errors.As(err, &pn) {
		t.Fatal("unanswered choose")
	}
	if _, err := a.Choose(ctx, Question{ID: "m"}, []Choice{{"1", "x"}}); err == nil || errors.As(err, &pn) {
		t.Fatal("bad flag value must fail, not need a person")
	}
	if ks, err := a.ChooseMany(ctx, Question{ID: "many"}, []Choice{{"a", ""}, {"b", ""}, {"c", ""}}); strings.Join(ks, ",") != "a,b" || err != nil {
		t.Fatal(ks, err)
	}
	if v, err := a.Input(ctx, Question{ID: "in"}, "", nil); v != "val" || err != nil {
		t.Fatal(v, err)
	}
	if _, err := a.Input(ctx, Question{ID: "absent"}, "a default is not a person's answer", nil); !errors.As(err, &pn) {
		t.Fatal("unanswered input took the default")
	}
	if _, err := a.Input(ctx, Question{ID: "in"}, "", func(string) error { return errors.New("bad") }); err == nil {
		t.Fatal("invalid flag value accepted")
	}
	if _, err := a.Secret(ctx, Question{ID: "in"}); !errors.As(err, &pn) {
		t.Fatal("secret from a flag")
	}
	plan := NewFlagAsker(nil, true)
	if ok, err := plan.Confirm(ctx, Question{Unattended: true}); ok || !errors.As(err, &pn) {
		t.Fatal("--plan confirmed")
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.Confirm(cctx, Question{Unattended: true}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled confirm")
	}
}

type fakeSecret struct{ v string }

func (f fakeSecret) ReadSecret(context.Context, string) (string, error) { return f.v, nil }

func TestTerminalAskerSecretAndErrors(t *testing.T) {
	r, w, _ := os.Pipe()
	defer r.Close()
	go func() { w.WriteString("x\nx\nx\nq\n"); w.Close() }()
	var out safeBuffer
	a := NewTerminalAsker(prompt.NewReader(r), &out, nil)
	var pn *PersonNeeded
	if _, err := a.Secret(context.Background(), Question{Text: "API key"}); !errors.As(err, &pn) {
		t.Fatal("nil secret reader must need a person")
	}
	if _, err := a.Choose(context.Background(), Question{Text: "pick"}, []Choice{{"1", "a"}}); !errors.Is(err, ErrSkip) {
		t.Fatalf("three invalid answers: %v", err)
	} else if strings.Contains(err.Error(), "skipped") {
		// the runner prints "skipped: " before the reason
		t.Errorf("the reason repeats the word: %q", err.Error())
	}
	if _, err := a.Choose(context.Background(), Question{Text: "pick"}, []Choice{{"1", "a"}}); !errors.Is(err, ErrQuit) {
		t.Fatalf("q: %v", err)
	}
	if _, err := a.Confirm(context.Background(), Question{Text: "go?"}); !errors.Is(err, ErrQuit) {
		t.Fatalf("end of input: %v", err)
	}
	a = NewTerminalAsker(prompt.NewReader(r), &out, fakeSecret{"k"})
	if v, err := a.Secret(context.Background(), Question{}); v != "k" || err != nil {
		t.Fatal(v, err)
	}
}

// ---- lock ----

func TestLockIsExclusiveAndReleased(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "em")
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	unlock()
	unlock() // twice is harmless
	again, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	again()
	if _, err := Lock(""); err == nil {
		t.Fatal("empty dir")
	}
}

// The lock is the operating system's: a killed holder releases it.
func TestLockReleasedWhenTheProcessDies(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "em")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$")
	cmd.Env = append(os.Environ(), "ENVMGR_SETUP_LOCK_HELPER="+dir)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := stdout.Read(buf); err != nil || string(buf[:6]) != "locked" {
		cmd.Process.Kill()
		t.Fatalf("helper: %q %v", buf, err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrLocked) {
		cmd.Process.Kill()
		t.Fatalf("not held by the helper: %v", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	var lerr error
	for i := 0; i < 50; i++ {
		var unlock func()
		if unlock, lerr = Lock(dir); lerr == nil {
			unlock()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("lock not released after the holder died: %v", lerr)
}

func TestLockHelperProcess(t *testing.T) {
	dir := os.Getenv("ENVMGR_SETUP_LOCK_HELPER")
	if dir == "" {
		t.Skip("helper")
	}
	if _, err := Lock(dir); err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	fmt.Print("locked")
	time.Sleep(time.Minute)
	os.Exit(0)
}

// ---- formatting ----

func TestFormatCommandAndRedaction(t *testing.T) {
	cases := []struct {
		goos string
		argv []string
		want string
	}{
		{"linux", []string{"envmgr", "dotfiles", "link", "--copy"}, "envmgr dotfiles link --copy"},
		{"linux", []string{"envmgr", "dotfiles", "clone", "git@github.com:ana/dotfiles.git", "/home/ana/my dotfiles"}, "envmgr dotfiles clone git@github.com:ana/dotfiles.git '/home/ana/my dotfiles'"},
		{"windows", []string{"envmgr", "dotfiles", "clone", "git@github.com:ana/dotfiles.git", `C:\Users\ana\dotfiles`}, `envmgr dotfiles clone 'git@github.com:ana/dotfiles.git' C:\Users\ana\dotfiles`},
		{"windows", []string{"envmgr", "set", "dev", "X", "a b"}, "envmgr set dev X 'a b'"},
		{"linux", []string{"git", "clone", "https://user:tok3n@example.com/r.git"}, "git clone 'https://***@example.com/r.git'"},
		{"linux", []string{"x", "it's"}, `x 'it'\''s'`},
		{"linux", []string{"x", "a\x1b[2Jb"}, `x 'a\x1b[2Jb'`},
		// PowerShell ends a single-quoted string at U+2018-U+201B too: the
		// argument stays one parenthesized ASCII expression.
		{"windows", []string{"envmgr", "dotfiles", "register", "C:\\Users\\x\u2019;Write-Output INJECTED;#"},
			`envmgr dotfiles register ('C:\Users\x' + [char]0x2019 + ';Write-Output INJECTED;#')`},
		{"windows", []string{"x", "\u2018a\u201ab\u201b"}, `x ('' + [char]0x2018 + 'a' + [char]0x201A + 'b' + [char]0x201B)`},
		{"linux", []string{"x", "/home/x\u2019;echo INJECTED;#"}, "x '/home/x\u2019;echo INJECTED;#'"},
	}
	for _, c := range cases {
		if got := FormatCommand(c.goos, c.argv); got != c.want {
			t.Errorf("FormatCommand(%s, %q) = %q, want %q", c.goos, c.argv, got, c.want)
		}
	}
	if got := RedactURL("see https://tok@h/x and ssh://git:pw@h:22/r"); got != "see https://***@h/x and ssh://***@h:22/r" {
		t.Fatal(got)
	}
	if got := RedactURL("https://example.com/a@b"); got != "https://example.com/a@b" {
		t.Fatalf("an @ in the path is not a credential: %s", got)
	}
}
