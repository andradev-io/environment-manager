package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// C10 #20: a trim removes the oldest rotated files first and stops at the
// first removal that fails, so the kept rotations are always the newest ones,
// with no gap. That is what the cursor's "c<stem>" fallback relies on: the
// file after audit-<stem>.jsonl is the one that followed it. With a gap (the
// oldest file held open, the next one removed), a stale cursor picked a newer
// file that starts with the same line and served entries newer than itself.

// c10caAppend appends one entry per label, whatever the rotation or the trim
// reports, and checks that each entry reached the current file.
func c10caAppend(t *testing.T, a *auditLogger, labels ...string) {
	t.Helper()
	for _, l := range labels {
		_ = a.Append(cursorEntry(l)) // a failed rotation or trim keeps the entry
		if last := hdlLastEntry(t, filepath.Dir(a.path)); last.Profile != l {
			t.Fatalf("entry %s was not appended (last is %s)", l, last.Profile)
		}
	}
}

// c10caRotated returns the rotated files of a, oldest first.
func c10caRotated(t *testing.T, a *auditLogger) []string {
	t.Helper()
	a.mu.Lock()
	rotated, err := a.hdlRotatedLocked()
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rotated))
	for i, f := range rotated {
		out[i] = f.path
	}
	return out
}

// c10caKept returns the profiles of every kept entry, oldest first: the
// rotated files in rotation order, then the current file.
func c10caKept(t *testing.T, a *auditLogger) []string {
	t.Helper()
	var out []string
	for _, p := range append(c10caRotated(t, a), a.path) {
		lines, err := hdlReadLines(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			var e auditEntry
			if err := json.Unmarshal(l, &e); err != nil {
				t.Fatalf("%s holds a line that does not parse: %q", filepath.Base(p), l)
			}
			out = append(out, e.Profile)
		}
	}
	return out
}

// c10caFollow pages from before to the end and returns the profiles served,
// or the error of the page that failed.
func c10caFollow(a *auditLogger, before string, limit int) ([]string, error) {
	var got []string
	for page := 0; page < 1000; page++ {
		entries, next, err := a.hdlPage(before, limit)
		if err != nil {
			return got, err
		}
		for _, e := range entries {
			got = append(got, e.Profile)
		}
		if next == "" {
			return got, nil
		}
		before = next
	}
	return got, errors.New("paging never ended")
}

// The scenario of the review: a cursor made in the current file F (anchor
// c<S1>); S1, the oldest rotation, is held open, so its removal fails in two
// trims in a row; F has rotated to S2, and S3 starts with the same line as
// S2. Before the fix the second trim removed S2 and the stale cursor served
// S3's entries (written after the cursor's page); now S2 stays until S1 is
// gone, the cursor serves its own next entries, and once S1 and S2 are
// removed it is refused.
func TestAuditTrimStopsAtTheFirstFailedRemoval(t *testing.T) {
	a, _ := cursorLogger(t)
	c10caAppend(t, a, "a001", "a002", "a003")
	c10caAppend(t, a, "same", "b001", "b002") // rotates a001..a003 into S1
	rotated := c10caRotated(t, a)
	if len(rotated) != 1 {
		t.Fatalf("set-up: %d rotated files, want 1", len(rotated))
	}
	s1 := rotated[0]
	entries, cursor, err := a.hdlPage("", 1)
	if err != nil || len(entries) != 1 || entries[0].Profile != "b002" {
		t.Fatalf("first page: %+v %v", entries, err)
	}
	if want := ".2.c" + a.hdlRotationStem(s1); !strings.HasSuffix(cursor, want) {
		t.Fatalf("set-up: cursor %q does not name line 2 of the file after S1 (%s)", cursor, want)
	}
	const next = "b001,same,a003,a002,a001"

	a.mu.Lock()
	a.removeHook = func(p string) error {
		if p == s1 {
			return errors.New("held open by another process")
		}
		return os.Remove(p)
	}
	a.mu.Unlock()
	c10caAppend(t, a, "same", "c001", "c002") // F rotates into S2; the new file starts with "same"
	s2 := c10caRotated(t, a)[1]
	c10caAppend(t, a, "d001", "d002", "d003") // S3 starts with "same"
	c10caAppend(t, a, "e001", "e002", "e003")
	c10caAppend(t, a, "f001", "f002", "f003") // five rotations: the trim of S1 fails
	c10caAppend(t, a, "g001")                 // six: S1 fails again
	for _, limit := range []int{1, 2, 5} {
		got, err := c10caFollow(a, cursor, limit)
		if err != nil || strings.Join(got, ",") != next {
			t.Fatalf("limit %d: the stale cursor served %v (error %v), want %s", limit, got, err, next)
		}
	}
	if n := len(c10caRotated(t, a)); n != 6 {
		t.Fatalf("%d rotated files while S1 is held, want 6 (the trim stops at S1)", n)
	}
	if _, err := os.Stat(s2); err != nil {
		t.Fatalf("S2 was removed while S1, an older file, stayed: %v", err)
	}

	// S1 can be removed again: the next append trims S1 and S2, and the
	// cursor, whose file is gone, is refused.
	a.mu.Lock()
	a.removeHook = nil
	a.mu.Unlock()
	c10caAppend(t, a, "g002", "g003", "h001")
	if n := len(c10caRotated(t, a)); n != maxAuditRotations {
		t.Fatalf("%d rotated files after the trim recovered, want %d", n, maxAuditRotations)
	}
	if got, err := c10caFollow(a, cursor, 5); !errors.Is(err, errHdlBadCursor) {
		t.Fatalf("a cursor whose file was trimmed served %v, error %v; want %v", got, err, errHdlBadCursor)
	}
}

// A model check over random runs: appends (a third of them the same line),
// rotated files held open (their removal fails) and released, renames that
// fail for a while, and cursors taken from the newest page and followed
// again later. After every step the kept files hold a suffix of everything
// appended (no gap), and every stale cursor serves exactly the kept entries
// older than the entry it was made after, or is refused: never an entry
// newer than that.
func TestAuditStaleCursorsNeverServeNewerEntries(t *testing.T) {
	type staleCursor struct {
		cursor string
		pos    int // index in history of the last entry its page served
	}
	served, refused := 0, 0
	for seed := uint64(1); seed <= 12; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0xc10ca))
			a, _ := cursorLogger(t)
			held := map[string]bool{}
			renameFails := false
			a.mu.Lock()
			a.removeHook = func(p string) error {
				if held[p] {
					return errors.New("held open")
				}
				return os.Remove(p)
			}
			a.renameHook = func(oldPath, newPath string) error {
				if renameFails {
					return errors.New("sharing violation")
				}
				return os.Rename(oldPath, newPath)
			}
			a.mu.Unlock()
			var history []string
			var cursors []staleCursor
			for step := 0; step < 120; step++ {
				switch r := rng.IntN(20); {
				case r < 12:
					label := fmt.Sprintf("x%03d", step)
					if rng.IntN(3) == 0 {
						label = "same"
					}
					c10caAppend(t, a, label)
					history = append(history, label)
				case r < 14:
					if files := c10caRotated(t, a); len(files) > 0 {
						held[files[rng.IntN(len(files))]] = true
					}
				case r < 16:
					clear(held)
				case r < 17:
					renameFails = !renameFails
				default:
					entries, next, err := a.hdlPage("", 1+rng.IntN(5))
					if err != nil {
						t.Fatalf("step %d: newest page: %v", step, err)
					}
					if next != "" {
						cursors = append(cursors, staleCursor{cursor: next, pos: len(history) - len(entries)})
					}
				}
				kept := c10caKept(t, a)
				start := len(history) - len(kept)
				if start < 0 || !slices.Equal(kept, history[start:]) {
					t.Fatalf("step %d: the kept entries are not the newest ones in order (a gap):\nkept    %v\nhistory %v", step, kept, history)
				}
				if step%8 != 7 {
					continue
				}
				if n := len(cursors); n > 10 {
					cursors = cursors[n-10:] // the newest ten are enough
				}
				live := cursors[:0]
				for _, c := range cursors {
					got, err := c10caFollow(a, c.cursor, 1+rng.IntN(20))
					if errors.Is(err, errHdlBadCursor) && len(got) == 0 {
						refused++
						continue // refused for good: its file is gone, or may be
					}
					if err != nil {
						t.Fatalf("step %d: cursor made after entry %d: %v (served %v)", step, c.pos, err, got)
					}
					var want []string
					for i := c.pos - 1; i >= start; i-- {
						want = append(want, history[i])
					}
					if !slices.Equal(got, want) {
						t.Fatalf("step %d: cursor made after entry %d served %v, want %v\nhistory %v", step, c.pos, got, want, history)
					}
					served++
					live = append(live, c)
				}
				cursors = live
			}
		})
	}
	t.Logf("stale cursors followed: %d served their next entries, %d refused", served, refused)
	if served < 50 || refused < 5 {
		t.Fatalf("the model check exercised too little: %d served, %d refused", served, refused)
	}
}
