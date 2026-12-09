package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pendingReplace leaves path missing with one of writeFileAtomic's temp files
// next to it holding content: the instant of a replace in which Windows tells
// a reader that path does not exist. It returns the temp file's path.
func pendingReplace(t *testing.T, path string, content []byte) string {
	t.Helper()
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*"+tempSuffix)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

// countingSleep stands in for time.Sleep: it counts the pauses and runs
// onPause (when set) with the pause's number, without waiting.
type countingSleep struct {
	n       int
	onPause func(n int)
}

func (s *countingSleep) sleep(time.Duration) {
	s.n++
	if s.onPause != nil {
		s.onPause(s.n)
	}
}

// TestReadStateFileWaitsOutReplace: a read that finds the file missing while
// a replace is under way (its temp file is there) waits for the rename and
// returns the new content. The old reader returned "does not exist" at once,
// which read as an empty state.
func TestReadStateFileWaitsOutReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), agentsFile)
	tmp := pendingReplace(t, path, []byte(`["new"]`))
	s := &countingSleep{onPause: func(n int) {
		if n == 3 { // the rename lands during the third pause
			if err := os.Rename(tmp, path); err != nil {
				t.Error(err)
			}
		}
	}}
	b, err := readStateFileWith(path, os.ReadFile, s.sleep)
	if err != nil || string(b) != `["new"]` {
		t.Fatalf("read during a replace: %q %v", b, err)
	}
	if s.n != 3 {
		t.Fatalf("%d pauses, want 3", s.n)
	}

	// The same with real time: the rename comes from another goroutine.
	path = filepath.Join(t.TempDir(), agentsFile)
	tmp = pendingReplace(t, path, []byte(`["later"]`))
	renamed := make(chan error, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		renamed <- os.Rename(tmp, path)
	}()
	b, err = readStateFile(path)
	if rerr := <-renamed; rerr != nil {
		t.Fatal(rerr)
	}
	if err != nil || string(b) != `["later"]` {
		t.Fatalf("read during a replace (real time): %q %v", b, err)
	}
}

// TestReadStateFileMissingIsQuick: with no replace under way, a missing file
// is reported missing after one more read, without a single pause.
func TestReadStateFileMissingIsQuick(t *testing.T) {
	path := filepath.Join(t.TempDir(), tagsFile)
	reads := 0
	read := func(p string) ([]byte, error) {
		reads++
		return os.ReadFile(p)
	}
	s := &countingSleep{}
	if _, err := readStateFileWith(path, read, s.sleep); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	if s.n != 0 || reads != 2 {
		t.Fatalf("missing file: %d pauses and %d reads, want 0 and 2", s.n, reads)
	}

	// Another file's temp file is no replace of this one.
	pendingReplace(t, filepath.Join(filepath.Dir(path), inventoryFile), []byte(`{}`))
	pendingReplace(t, filepath.Join(filepath.Dir(path), "tags.jsonx"), []byte(`{}`))
	if _, err := readStateFileWith(path, os.ReadFile, s.sleep); !errors.Is(err, os.ErrNotExist) || s.n != 0 {
		t.Fatalf("missing file next to other temp files: %v after %d pauses", err, s.n)
	}

	// The real reader, end to end: it does not wait out the retry budget.
	start := time.Now()
	if _, err := readStateFile(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	if d := time.Since(start); d >= stateReadPause*stateReadTries {
		t.Fatalf("a missing file took %v", d)
	}
}

// TestReadStateFileIgnoresStaleTemp: a temp file a writer left behind when it
// died (older than lockStaleAfter) is not waited for.
func TestReadStateFileIgnoresStaleTemp(t *testing.T) {
	path := filepath.Join(t.TempDir(), inventoryFile)
	tmp := pendingReplace(t, path, []byte(`{}`))
	old := time.Now().Add(-lockStaleAfter - time.Minute)
	if err := os.Chtimes(tmp, old, old); err != nil {
		t.Fatal(err)
	}
	s := &countingSleep{}
	if _, err := readStateFileWith(path, os.ReadFile, s.sleep); !errors.Is(err, os.ErrNotExist) || s.n != 0 {
		t.Fatalf("stale temp file: %v after %d pauses", err, s.n)
	}
}

// TestReadStateFileGivesUp: a replace that never ends is waited for at most
// the retry budget, then the file is reported missing.
func TestReadStateFileGivesUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), agentsFile)
	pendingReplace(t, path, []byte(`[]`))
	s := &countingSleep{}
	if _, err := readStateFileWith(path, os.ReadFile, s.sleep); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stuck replace: %v", err)
	}
	if s.n != stateReadTries {
		t.Fatalf("%d pauses, want the budget of %d", s.n, stateReadTries)
	}
}

// TestReadStateFileRereadsAfterReplaceEnds: the read fails during the replace
// and the rename finishes before the reader looks for the temp file, so there
// is none. One more read finds the new content: "no temp file" alone does not
// prove the file missing.
func TestReadStateFileRereadsAfterReplaceEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), agentsFile)
	tmp := pendingReplace(t, path, []byte(`["kid"]`))
	reads := 0
	read := func(p string) ([]byte, error) {
		reads++
		if reads == 1 {
			// Told "does not exist", then the rename completes.
			if err := os.Rename(tmp, p); err != nil {
				t.Fatal(err)
			}
			return nil, &os.PathError{Op: "open", Path: p, Err: os.ErrNotExist}
		}
		return os.ReadFile(p)
	}
	s := &countingSleep{}
	b, err := readStateFileWith(path, read, s.sleep)
	if err != nil || string(b) != `["kid"]` {
		t.Fatalf("read after the replace ended: %q %v", b, err)
	}
	if s.n != 0 {
		t.Fatalf("%d pauses, want none", s.n)
	}
}

// TestChildNotRevokedDuringStateReplace: a child that asks while agents.json
// is being replaced is still accepted, by the credential check and over the
// network; the old hub answered it 401, and the child stopped for good.
func TestChildNotRevokedDuringStateReplace(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	path := filepath.Join(e.st.Dir(), agentsFile)
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, check := range []struct {
		name string
		run  func() error
	}{
		{"authenticate", func() error { _, err := e.st.AuthenticateAgent(c.binding.Credential); return err }},
		{"ping", func() error { _, err := a.Ping(context.Background()); return err }},
	} {
		// agents.json moves into a temp file name: missing, with the
		// replace's temp file next to it, until it is renamed back.
		tmp := fmt.Sprintf("%s.%d%s", path, 1000+i, tempSuffix)
		if err := os.Rename(path, tmp); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		if err := os.Chtimes(tmp, now, now); err != nil {
			t.Fatal(err)
		}
		renamed := make(chan error, 1)
		go func() {
			time.Sleep(30 * time.Millisecond)
			renamed <- os.Rename(tmp, path)
		}()
		err := check.run()
		if rerr := <-renamed; rerr != nil {
			t.Fatal(rerr)
		}
		if err != nil {
			t.Fatalf("%s while agents.json is replaced: %v", check.name, err)
		}
	}
}
