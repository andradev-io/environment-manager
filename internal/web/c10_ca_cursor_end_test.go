package web

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// C10 #25: a cursor names the last entry it served, so its line index is a
// line of its file. An index equal to the file's line count (or past it) is
// never handed out and is refused like any other forged cursor; it used to
// serve the file's newest entries again.
func TestAuditCursorAtTheEndOfItsFileRefused(t *testing.T) {
	a, parent := cursorLogger(t)
	cursorAppend(t, a, "p001", "p002", "p003")
	first, err := hdlFirstLine(filepath.Join(parent, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	id := hdlFileID(first)
	for _, idx := range []int{3, 4} {
		c := id + "." + strconv.Itoa(idx) + ".c"
		if entries, _, err := a.hdlPage(c, 10); !errors.Is(err, errHdlBadCursor) {
			var served []string
			for _, e := range entries {
				served = append(served, e.Profile)
			}
			t.Fatalf("cursor %q into a file of 3 lines: served %v, error %v; want %v", c, served, err, errHdlBadCursor)
		}
	}
	// The cursor of the newest line is one the hub hands out: it serves the
	// older entries.
	if got := strings.Join(cursorFollow(t, a, id+".2.c", 10), ","); got != "p002,p001" {
		t.Fatalf("cursor after p003 served %s, want p002,p001", got)
	}
	// And every cursor the hub hands out is accepted.
	if got := strings.Join(cursorFollow(t, a, "", 1), ","); got != "p003,p002,p001" {
		t.Fatalf("paging one entry at a time served %s, want p003,p002,p001", got)
	}
}
