package web

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// C10 #22: what goes wrong around a rotation is reported as what it is, on
// one line: a rename or a size check that failed is a failed rotation (the
// entry stays in the current file and the next append rotates), and an old
// rotation that could not be removed is a failed removal, tried again on
// every later append until it works.

// c10caBigFile is the os.FileInfo of a current file far past any rotation
// threshold.
type c10caBigFile struct{}

func (c10caBigFile) Name() string       { return "audit.jsonl" }
func (c10caBigFile) Size() int64        { return 1 << 40 }
func (c10caBigFile) Mode() fs.FileMode  { return 0o600 }
func (c10caBigFile) ModTime() time.Time { return time.Time{} }
func (c10caBigFile) IsDir() bool        { return false }
func (c10caBigFile) Sys() any           { return nil }

// The file rotated, but an old rotation could not be removed: Append says
// so, not that the rotation failed (it worked: the current file holds only
// the new entry). The next append, which does not rotate, tries the removal
// again, and once it works the kept rotations are back to
// maxAuditRotations at once, not one rotation later.
func TestAuditTrimFailureReportedAndRetried(t *testing.T) {
	a, parent := cursorLogger(t)
	held := errors.New("held open by another process")
	a.mu.Lock()
	a.removeHook = func(string) error { return held }
	a.mu.Unlock()
	// Three lines per file: after 15 appends, 4 rotated files and a full
	// current file.
	for i := 0; i < 15; i++ {
		if err := a.Append(cursorEntry(fmt.Sprintf("p%03d", i))); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	err := a.Append(cursorEntry("p015")) // the fifth rotation: its trim fails
	if err == nil {
		t.Fatal("the failed removal of an old rotation was not reported")
	}
	if !errors.Is(err, held) || !strings.Contains(err.Error(), "could not be removed") {
		t.Fatalf("the failed removal is not named: %v", err)
	}
	if strings.Contains(err.Error(), "rotation failed") || strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("a failed removal reported as a failed rotation, or on several lines: %q", err)
	}
	if entries := hdlAuditEntries(t, parent); len(entries) != 1 || entries[0].Profile != "p015" {
		t.Fatalf("the file did not rotate: the current file holds %d entries", len(entries))
	}
	if n := len(c10caRotated(t, a)); n != maxAuditRotations+1 {
		t.Fatalf("%d rotated files, want %d", n, maxAuditRotations+1)
	}

	// No rotation in this append: the removal is tried again.
	if err := a.Append(cursorEntry("p016")); !errors.Is(err, held) {
		t.Fatalf("the next append did not try the removal again: %v", err)
	}

	// The removal works again: the next append, a recorded one that does
	// not rotate (the current file holds two of its three lines), trims and
	// logs nothing.
	a.mu.Lock()
	a.removeHook = nil
	a.mu.Unlock()
	var logBuf bytes.Buffer
	h := &apiHandlers{parentDir: parent, log: log.New(&logBuf, "", 0)}
	h.record(auditEntry{Op: "tags.set", Machine: "m", Profile: "rec1", Result: "ok"})
	if logBuf.Len() != 0 {
		t.Fatalf("record logged %q after the removal works again", logBuf.String())
	}
	if n := len(c10caRotated(t, a)); n != maxAuditRotations {
		t.Fatalf("%d rotated files after the removal works again, want %d", n, maxAuditRotations)
	}
	var current []string
	for _, e := range hdlAuditEntries(t, parent) {
		current = append(current, e.Profile)
	}
	if strings.Join(current, ",") != "p015,p016,rec1" {
		t.Fatalf("current file %v, want p015,p016,rec1 (no rotation since p015)", current)
	}
}

// A size check that fails for another reason than a missing file is a
// failed rotation: the entry is kept in the current file and the failure is
// logged. It used to skip the rotation without a word.
func TestAuditSizeCheckFailureReported(t *testing.T) {
	parent := t.TempDir()
	a := auditFor(parent)
	refused := errors.New("stat refused")
	a.mu.Lock()
	a.statHook = func(string) (os.FileInfo, error) { return nil, refused }
	a.mu.Unlock()
	err := a.Append(cursorEntry("p001"))
	if !errors.Is(err, refused) || !strings.Contains(err.Error(), "rotation failed") {
		t.Fatalf("a failed size check was not reported as a failed rotation: %v", err)
	}
	if last := hdlLastEntry(t, parent); last.Profile != "p001" {
		t.Fatalf("entry not kept: last is %s", last.Profile)
	}
	var logBuf bytes.Buffer
	h := &apiHandlers{parentDir: parent, log: log.New(&logBuf, "", 0)}
	h.record(auditEntry{Op: "tags.set", Machine: "m", Result: "ok"})
	if got := logBuf.String(); !strings.Contains(got, "rotation failed: stat refused") || strings.Count(got, "\n") != 1 {
		t.Fatalf("record logged %q, want one line naming the failed size check", got)
	}
	if last := hdlLastEntry(t, parent); last.Op != "tags.set" {
		t.Fatalf("recorded entry not kept: last is %+v", last)
	}
}

// When the append fails as well as the rotation before it, both are in one
// error on one line (errors.Join put them on two lines, which split the
// hub's log entry).
func TestAuditAppendAndRotationFailureOnOneLine(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone") // never created
	a := &auditLogger{
		path:     filepath.Join(gone, "audit.jsonl"),
		maxBytes: 100,
		statHook: func(string) (os.FileInfo, error) { return c10caBigFile{}, nil },
	}
	err := a.Append(cursorEntry("p001"))
	if err == nil {
		t.Fatal("an append into a missing folder was not reported")
	}
	if msg := err.Error(); strings.ContainsAny(msg, "\r\n") || !strings.Contains(msg, "rotation failed") || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("want one line naming the failed append and the failed rotation, got %q", msg)
	}
}
