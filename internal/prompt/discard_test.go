package prompt

import (
	"errors"
	"os"
	"testing"
)

func withDiscardTerminal(t *testing.T, fn func(*os.File) (int, error)) {
	t.Helper()
	old := discardTerminal
	discardTerminal = fn
	t.Cleanup(func() { discardTerminal = old })
}

func TestDiscardTypedAheadDropsHeldAndQueuedInput(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var got *os.File
	withDiscardTerminal(t, func(x *os.File) (int, error) { got = x; return 3, nil })
	r := NewReader(f)
	r.held = []byte("y\n")
	n, err := r.DiscardTypedAhead()
	if err != nil || n != 5 || got != f {
		t.Fatalf("n %d err %v file %v", n, err, got)
	}
	if len(r.held) != 0 {
		t.Fatal("held input kept")
	}
}

func TestDiscardTypedAheadFailures(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	withDiscardTerminal(t, func(*os.File) (int, error) { return 0, errors.New("flush failed") })
	if _, err := NewReader(f).DiscardTypedAhead(); !errors.Is(err, ErrStaleInput) {
		t.Fatalf("flush error: %v", err)
	}
	withDiscardTerminal(t, func(*os.File) (int, error) { t.Fatal("flushed while a read is pending"); return 0, nil })
	r := NewReader(f)
	r.inflight = make(chan byteResult)
	if _, err := r.DiscardTypedAhead(); !errors.Is(err, ErrStaleInput) {
		t.Fatalf("pending read: %v", err)
	}
	if n, err := (*Reader)(nil).DiscardTypedAhead(); n != 0 || err != nil {
		t.Fatalf("nil reader: %d %v", n, err)
	}
}

// The real terminal side touches nothing on a file that is not a terminal:
// lines in a regular file stay readable.
func TestDiscardTypedAheadLeavesAFileAlone(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("yes\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	r := NewReader(f)
	if n, err := r.DiscardTypedAhead(); n != 0 || err != nil {
		t.Fatalf("file: %d %v", n, err)
	}
}
