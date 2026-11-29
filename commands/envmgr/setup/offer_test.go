package setup

import (
	"bytes"
	gocontext "context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
)

type offerFixture struct {
	t       *testing.T
	dir     string // ENVMGR_HOME
	stdin   *os.File
	out     bytes.Buffer
	term    map[string]bool // "in", "out", "err"
	files   map[*os.File]string
	wizard  int
	wizErr  error
	dirErr  error
	stdoutF *os.File
	stderrF *os.File
}

func newOfferFixture(t *testing.T, input string) *offerFixture {
	t.Helper()
	f := &offerFixture{t: t, dir: filepath.Join(t.TempDir(), "envmgr-home"), term: map[string]bool{"in": true, "out": true, "err": true}}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	if _, err := w.WriteString(input); err != nil {
		t.Fatal(err)
	}
	w.Close()
	f.stdin = r
	// Stand-ins for stdout and stderr: only their identity matters.
	tmp := t.TempDir()
	for _, p := range []**os.File{&f.stdoutF, &f.stderrF} {
		file, err := os.CreateTemp(tmp, "std")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { file.Close() })
		*p = file
	}
	f.files = map[*os.File]string{f.stdin: "in", f.stdoutF: "out", f.stderrF: "err"}
	return f
}

func (f *offerFixture) offer() (bool, error) {
	d := offerDeps{
		stdin: f.stdin, stdout: f.stdoutF, stderr: f.stderrF, errw: &f.out,
		isTerminal: func(file *os.File) bool { return f.term[f.files[file]] },
		storeDir: func() (string, error) {
			if f.dirErr != nil {
				return "", f.dirErr
			}
			return f.dir, nil
		},
		now:       func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) },
		runWizard: func(gocontext.Context) error { f.wizard++; return f.wizErr },
	}
	return offer(gocontext.Background(), d)
}

func (f *offerFixture) marker() (offerMarker, bool) {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, OfferFile))
	if errors.Is(err, os.ErrNotExist) {
		return offerMarker{}, false
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var m offerMarker
	if err := json.Unmarshal(b, &m); err != nil {
		f.t.Fatal(err)
	}
	return m, true
}

func (f *offerFixture) write(rel, content string) {
	f.t.Helper()
	p := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// No offer unless stdin, stdout and stderr are all terminals: nothing is
// asked, read or written (a captured stdout means eval).
func TestOfferNeedsThreeTerminals(t *testing.T) {
	for _, off := range []string{"in", "out", "err"} {
		f := newOfferFixture(t, "y\n")
		f.term[off] = false
		ran, err := f.offer()
		if ran || err != nil || f.wizard != 0 {
			t.Errorf("%s not a terminal: ran %v err %v wizard %d", off, ran, err, f.wizard)
		}
		if f.out.Len() != 0 {
			t.Errorf("%s not a terminal: printed %q", off, f.out.String())
		}
		if _, err := os.Stat(f.dir); err == nil {
			t.Errorf("%s not a terminal: ENVMGR_HOME created", off)
		}
	}
}

// Not fresh: a profile, dotfiles.json or the marker. No question.
func TestOfferOnlyOnAFreshMachine(t *testing.T) {
	for _, rel := range []string{"profiles/dev.json", "dotfiles.json", OfferFile} {
		f := newOfferFixture(t, "y\n")
		f.write(rel, "{}")
		ran, err := f.offer()
		if ran || err != nil || f.wizard != 0 || f.out.Len() != 0 {
			t.Errorf("%s present: ran %v err %v wizard %d printed %q", rel, ran, err, f.wizard, f.out.String())
		}
	}
	// A profiles folder without a profile is still fresh.
	f := newOfferFixture(t, "n\n")
	if err := os.MkdirAll(filepath.Join(f.dir, "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.offer(); err != nil || !strings.Contains(f.out.String(), offerQuestion) {
		t.Errorf("empty profiles folder: no offer (%v) %q", err, f.out.String())
	}
}

// A detection error is no offer.
func TestOfferDetectionErrorIsNoOffer(t *testing.T) {
	f := newOfferFixture(t, "y\n")
	f.dirErr = errors.New("no config dir")
	if ran, err := f.offer(); ran || err != nil || f.out.Len() != 0 {
		t.Errorf("ran %v err %v printed %q", ran, err, f.out.String())
	}
	// ENVMGR_HOME is a file: profiles cannot be listed.
	f = newOfferFixture(t, "y\n")
	if err := os.MkdirAll(filepath.Dir(f.dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ran, err := f.offer(); ran || err != nil || f.out.Len() != 0 {
		t.Errorf("unreadable home: ran %v err %v printed %q", ran, err, f.out.String())
	}
}

// The fresh check itself writes nothing (here: the folder does not exist and
// still does not afterwards).
func TestFreshTouchesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "envmgr-home")
	ok, err := fresh(dir)
	if !ok || err != nil {
		t.Fatalf("fresh = %v, %v", ok, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fresh created %s", dir)
	}
}

// No: the marker says no, the wizard does not run, the caller opens the TUI.
// Asked again: never.
func TestOfferNo(t *testing.T) {
	for _, answer := range []string{"n\n", "\n", "q\n", "yess\n"} {
		f := newOfferFixture(t, answer)
		ran, err := f.offer()
		if ran || err != nil || f.wizard != 0 {
			t.Errorf("%q: ran %v err %v wizard %d", answer, ran, err, f.wizard)
		}
		if !strings.Contains(f.out.String(), offerQuestion+" [y/N]") {
			t.Errorf("%q: question %q", answer, f.out.String())
		}
		if m, ok := f.marker(); !ok || m.Answer != "no" {
			t.Errorf("%q: marker %+v %v", answer, m, ok)
		}
		f2 := newOfferFixture(t, "y\n")
		f2.dir = f.dir
		if ran, _ := f2.offer(); ran || f2.out.Len() != 0 {
			t.Errorf("%q: asked a second time", answer)
		}
	}
}

// Yes: the marker says yes and the wizard runs; its exit error is returned.
func TestOfferYesRunsTheWizard(t *testing.T) {
	f := newOfferFixture(t, "y\n")
	f.wizErr = exitcode.New(exitcode.NeedsPerson, nil)
	ran, err := f.offer()
	if !ran || f.wizard != 1 || exitcode.Code(err) != exitcode.NeedsPerson {
		t.Fatalf("ran %v wizard %d err %v", ran, f.wizard, err)
	}
	if m, ok := f.marker(); !ok || m.Answer != "yes" {
		t.Errorf("marker %+v %v", m, ok)
	}
}

// End of input at the question is not an answer: no marker, no wizard.
func TestOfferEndOfInput(t *testing.T) {
	f := newOfferFixture(t, "")
	ran, err := f.offer()
	if ran || err != nil || f.wizard != 0 {
		t.Errorf("ran %v err %v wizard %d", ran, err, f.wizard)
	}
	if _, ok := f.marker(); ok {
		t.Error("end of input wrote the marker")
	}
}
