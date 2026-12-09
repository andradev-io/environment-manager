package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestC10clAuditBackupIsNotARotation (C10 #21): a copy the admin saved next
// to the log as audit-<date>.jsonl is not a rotation. Its entries are not
// paged as history, and the trim never deletes it, however many rotations
// follow. Only 19-digit stems (the width of a UnixNano stamp, as rotation
// names them) and the legacy "<19 digits>-<i>" form are rotations.
func TestC10clAuditBackupIsNotARotation(t *testing.T) {
	a, parent := cursorLogger(t)
	cursorAppend(t, a, "p001", "p002")
	backup := filepath.Join(parent, "audit-20261209.jsonl")
	var b strings.Builder
	for _, p := range []string{"bk01", "bk02"} {
		line, err := json.Marshal(cursorEntry(p))
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(backup, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	served := func() string { return strings.Join(cursorFollow(t, a, "", 2), ",") }
	if got := served(); got != "p002,p001" {
		t.Fatalf("paged %s, want p002,p001 (the backup is not history)", got)
	}
	// Enough appends for more rotations than are kept: the trim removes
	// rotations, never the backup.
	for i := 0; i < 3*(maxAuditRotations+2); i++ {
		cursorAppend(t, a, fmt.Sprintf("x%03d", i))
	}
	a.mu.Lock()
	rotated, err := a.hdlRotatedLocked()
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(rotated) != maxAuditRotations {
		t.Fatalf("%d rotated files, want %d", len(rotated), maxAuditRotations)
	}
	for _, f := range rotated {
		stem := a.hdlRotationStem(f.path)
		if len(stem) != 19 || strings.Trim(stem, "0123456789") != "" {
			t.Fatalf("rotated file stem %q is not 19 digits", stem)
		}
	}
	if got, err := os.ReadFile(backup); err != nil || string(got) != b.String() {
		t.Fatalf("the backup was removed or changed: %v", err)
	}
	if got := served(); strings.Contains(got, "bk0") {
		t.Fatalf("the backup's entries were paged: %s", got)
	}
}

// TestC10clRotationStems (C10 #21): the stems the logger takes as its own.
func TestC10clRotationStems(t *testing.T) {
	for stem, want := range map[string]bool{
		"1765270800000000000":    true,  // a UnixNano stamp
		"0000000000000000000":    true,  // a clamped stamp, zero-padded
		"1765270800000000000-1":  true,  // the legacy collision name
		"1765270800000000000-12": true,  // its suffix may have more digits
		"20261209":               false, // a date: an admin's backup
		"1000":                   false,
		"176527080000000000":     false, // 18 digits
		"17652708000000000000":   false, // 20 digits
		"20261209-1":             false,
		"1765270800000000000-":   false,
		"1765270800000000000-x":  false,
		"-1":                     false,
		"":                       false,
	} {
		if _, _, ok := hdlParseRotationStem(stem); ok != want {
			t.Fatalf("hdlParseRotationStem(%q) = %v, want %v", stem, ok, want)
		}
	}
	// A cursor anchor follows the same rule.
	if hdlValidAnchor("r20261209") || hdlValidAnchor("c20261209") || !hdlValidAnchor("r1765270800000000000") {
		t.Fatal("cursor anchors do not follow the 19-digit rule")
	}
}
