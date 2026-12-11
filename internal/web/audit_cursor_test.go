package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Audit paging when two audit files start with the same line: identical
// entries (same second, same names, same result) written around two
// rotations. A cursor must still name the one file it was made in.

// cursorEntry is an audit entry with a fixed time, so two entries with the
// same profile are byte-identical lines.
func cursorEntry(profile string) auditEntry {
	return auditEntry{Ts: "2026-12-09T10:00:00Z", Who: "admin", Machine: "m", Op: "profiles.set", Profile: profile, Result: "ok"}
}

// cursorLogger returns the logger of a new parent directory, rotating after
// three lines: every profile label used here has four characters, so every
// line has the same length.
func cursorLogger(t *testing.T) (*auditLogger, string) {
	t.Helper()
	parent := t.TempDir()
	line, err := json.Marshal(cursorEntry("same"))
	if err != nil {
		t.Fatal(err)
	}
	a := auditFor(parent)
	a.mu.Lock()
	a.maxBytes = 3 * (len(line) + 1)
	a.mu.Unlock()
	return a, parent
}

// cursorAppend appends one entry per profile label.
func cursorAppend(t *testing.T, a *auditLogger, profiles ...string) {
	t.Helper()
	for _, p := range profiles {
		if err := a.Append(cursorEntry(p)); err != nil {
			t.Fatalf("append %s: %v", p, err)
		}
	}
}

// cursorFollow pages from before (the newest entry when empty) to the end
// and returns the profiles in the order served.
func cursorFollow(t *testing.T, a *auditLogger, before string, limit int) []string {
	t.Helper()
	var got []string
	for page := 0; page < 100; page++ {
		entries, next, err := a.hdlPage(before, limit)
		if err != nil {
			t.Fatalf("limit %d, page %d (before %q): %v; served so far %v", limit, page, before, err, got)
		}
		for _, e := range entries {
			got = append(got, e.Profile)
		}
		if next == "" {
			return got
		}
		if len(entries) == 0 {
			t.Fatalf("limit %d: an empty page with a next cursor", limit)
		}
		before = next
	}
	t.Fatalf("limit %d: paging never ended; served %v", limit, got)
	return nil
}

// cursorFirstLines returns the first line of every audit file of parent.
func cursorFirstLines(t *testing.T, parent string) []string {
	t.Helper()
	var out []string
	for _, f := range hdlAuditFiles(t, parent) {
		first, err := hdlFirstLine(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(first))
	}
	return out
}

// Two rotated files start with the same line: paging reaches every entry
// once, newest first, whatever the page size, so a cursor into the older
// file never jumps back into the newer one (before the fix the walk looped
// between them).
func TestAuditCursorTwoRotatedFilesWithTheSameFirstLine(t *testing.T) {
	a, parent := cursorLogger(t)
	cursorAppend(t, a, "same", "a001", "a002", "same", "b001", "b002", "c001")
	firsts := cursorFirstLines(t, parent)
	same, err := json.Marshal(cursorEntry("same"))
	if err != nil {
		t.Fatal(err)
	}
	if len(firsts) != 3 || firsts[1] != string(same) || firsts[2] != string(same) {
		t.Fatalf("set-up: want the current file and two rotated files starting with the same line, got %q", firsts)
	}
	want := "c001,b002,b001,same,a002,a001,same"
	for _, limit := range []int{1, 2, 3, 4, 7, 100} {
		if got := strings.Join(cursorFollow(t, a, "", limit), ","); got != want {
			t.Fatalf("limit %d: paged %s, want %s", limit, got, want)
		}
	}
}

// A cursor made in the current file still names that file after it is
// rotated, also when the new current file starts with the same line.
func TestAuditCursorCurrentFileRotatedAfterTheCursor(t *testing.T) {
	a, _ := cursorLogger(t)
	cursorAppend(t, a, "p001", "p002", "p003", "same", "b001")
	entries, next, err := a.hdlPage("", 1)
	if err != nil || len(entries) != 1 || entries[0].Profile != "b001" || next == "" {
		t.Fatalf("first page: %+v %q %v", entries, next, err)
	}
	// The current file fills up and rotates; the new one starts with the
	// same line as the file the cursor was made in.
	cursorAppend(t, a, "b002", "same")
	if got := strings.Join(cursorFollow(t, a, next, 1), ","); got != "same,p003,p002,p001" {
		t.Fatalf("after the rotation the cursor paged %s, want same,p003,p002,p001", got)
	}
}

// Rotated files with the legacy "<unixnano>-<i>" names (older builds) page
// like the others, also when every file starts with the same line, and a
// cursor made in a current file that follows a legacy name finds that file
// after it rotates.
func TestAuditCursorLegacyRotationNames(t *testing.T) {
	a, parent := cursorLogger(t)
	for name, profiles := range map[string][]string{
		"audit-1000000000000001000.jsonl":   {"same", "a001"},
		"audit-1000000000000001000-1.jsonl": {"same", "b001"},
		"audit-1000000000000001000-2.jsonl": {"same", "c001"},
	} {
		var b strings.Builder
		for _, p := range profiles {
			line, err := json.Marshal(cursorEntry(p))
			if err != nil {
				t.Fatal(err)
			}
			b.Write(line)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(parent, name), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cursorAppend(t, a, "same", "d001")
	want := "d001,same,c001,same,b001,same,a001,same"
	for _, limit := range []int{1, 2, 3, 8} {
		if got := strings.Join(cursorFollow(t, a, "", limit), ","); got != want {
			t.Fatalf("limit %d: paged %s, want %s", limit, got, want)
		}
	}
	entries, next, err := a.hdlPage("", 1)
	if err != nil || len(entries) != 1 || entries[0].Profile != "d001" || next == "" {
		t.Fatalf("first page: %+v %q %v", entries, next, err)
	}
	cursorAppend(t, a, "e001", "same") // rotates the file the cursor was made in
	if got := strings.Join(cursorFollow(t, a, next, 1), ","); got != "same,c001,same,b001,same,a001,same" {
		t.Fatalf("after the rotation the cursor paged %s, want same,c001,same,b001,same,a001,same", got)
	}
}

// A cursor made before the log ever rotated follows its file into the
// rotated set, and is refused once trimming may have removed that file, and
// after it did.
func TestAuditCursorFromBeforeTheFirstRotation(t *testing.T) {
	a, parent := cursorLogger(t)
	cursorAppend(t, a, "q001", "q002")
	_, next, err := a.hdlPage("", 1)
	if err != nil || next == "" {
		t.Fatalf("first page: %q %v", next, err)
	}
	cursorAppend(t, a, "q003", "q004") // rotates the file the cursor was made in
	if got := strings.Join(cursorFollow(t, a, next, 1), ","); got != "q001" {
		t.Fatalf("after one rotation the cursor paged %s, want q001", got)
	}
	for i := 5; ; i++ {
		a.mu.Lock()
		rotated, err := a.hdlRotatedLocked()
		a.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if len(rotated) >= maxAuditRotations {
			break
		}
		cursorAppend(t, a, fmt.Sprintf("q%03d", i))
	}
	if _, _, err := a.hdlPage(next, 1); !errors.Is(err, errHdlBadCursor) {
		t.Fatalf("a cursor whose file trimming may have removed: %v, want %v", err, errHdlBadCursor)
	}
	cursorAppend(t, a, "x001", "x002", "x003") // one more rotation trims the oldest file
	if strings.Contains(hdlAuditRaw(t, parent), `"profile":"q001"`) {
		t.Fatal("set-up: the first file was not trimmed")
	}
	if _, _, err := a.hdlPage(next, 1); !errors.Is(err, errHdlBadCursor) {
		t.Fatalf("a cursor whose file was trimmed: %v, want %v", err, errHdlBadCursor)
	}
}

// A cursor in the older "<file id>.<line index>" form is refused as invalid
// (cursors are short-lived paging tokens), as is a cursor with an unknown
// anchor, a rotation stamp the log does not hold, a file id that is not the
// named file's or a line index past its end.
func TestAuditCursorOldAndForeignFormsRefused(t *testing.T) {
	a, parent := cursorLogger(t)
	cursorAppend(t, a, "r001", "r002", "r003", "r004")
	_, next, err := a.hdlPage("", 1)
	if err != nil || next == "" {
		t.Fatalf("first page: %q %v", next, err)
	}
	if _, _, err := a.hdlPage(next, 1); err != nil {
		t.Fatalf("the cursor just made: %v", err)
	}
	parts := strings.Split(next, ".")
	if len(parts) != 3 || len(parts[0]) != hdlCursorIDLen {
		t.Fatalf("cursor %q is not a file id, a line index and an anchor", next)
	}
	if _, err := strconv.Atoi(parts[1]); err != nil {
		t.Fatalf("cursor %q: line index %q", next, parts[1])
	}
	id, idx, anchor := parts[0], parts[1], parts[2]
	firsts := cursorFirstLines(t, parent)
	for _, c := range []string{
		id + "." + idx,                                        // the older form
		hdlFileID([]byte(firsts[0])) + ".0",                   // the older form, current file
		id + "." + idx + ".x123",                              // unknown anchor kind
		id + "." + idx + ".r",                                 // a rotated file without its stamp
		id + "." + idx + ".r1",                                // a rotation the log does not hold
		id + "." + idx + ".c1",                                // the file after a rotation the log does not hold
		id + "." + idx + ".c12-",                              // not a stamp
		id + "." + idx + ".c." + "1",                          // an extra part
		id + "." + idx + "." + anchor + ".",                   // an empty extra part
		hdlFileID([]byte("other")) + "." + idx + "." + anchor, // not the named file's first line
		id + ".99." + anchor,                                  // past the end of the file
	} {
		if _, _, err := a.hdlPage(c, 1); !errors.Is(err, errHdlBadCursor) {
			t.Fatalf("cursor %q: %v, want %v", c, err, errHdlBadCursor)
		}
	}
}
