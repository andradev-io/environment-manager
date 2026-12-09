package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// C10 #17: an entry cut short at the end of the current file (a crash, or a
// full disk that let only part of the write through) never swallows the
// next entry. The next append starts a new line first, so the fragment stays
// a line of its own, which paging skips, and every later entry is served by
// GET /api/v1/audit. An entry that lost only its newline is served as well.
func TestAuditTornLastLineKeepsTheNextEntry(t *testing.T) {
	e := newPhaseCEnv(t)
	a := auditFor(e.parent)
	path := filepath.Join(e.parent, "audit.jsonl")
	writeRaw := func(text string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	whole, err := json.Marshal(cursorEntry("p003"))
	if err != nil {
		t.Fatal(err)
	}
	const fragment = `{"ts":"2026-12-09T10:00:00Z","who":"admin","machine":"m","op":"profiles.se`

	cursorAppend(t, a, "p001")
	writeRaw(fragment) // entry cut short: no closing brace, no newline
	cursorAppend(t, a, "p002")
	writeRaw(string(whole)) // a whole entry that lost only its newline
	cursorAppend(t, a, "p004")

	const want = "p004,p003,p002,p001"
	for _, limit := range []int{1, 2, 3, 10} {
		if got := strings.Join(cursorFollow(t, a, "", limit), ","); got != want {
			t.Fatalf("limit %d: paged %s, want %s", limit, got, want)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 5 || lines[1] != fragment || lines[3] != string(whole) {
		t.Fatalf("the fragment and the entry without its newline are not lines of their own: %d lines:\n%s", len(lines), raw)
	}
	rec := e.req(t, http.MethodGet, "/api/v1/audit", authFull, nil)
	hdlWant(t, "audit page", rec, http.StatusOK)
	var resp auditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, en := range resp.Entries {
		got = append(got, en.Profile)
	}
	if strings.Join(got, ",") != want || resp.Next != "" {
		t.Fatalf("GET /api/v1/audit served %v (next %q), want %s", got, resp.Next, want)
	}
}

// A file that ends in its newline, the usual case, gets no empty line, and
// the first entry of a new file starts the file.
func TestAuditAppendAddsNoEmptyLine(t *testing.T) {
	a, parent := cursorLogger(t)
	cursorAppend(t, a, "p001", "p002")
	raw, err := os.ReadFile(filepath.Join(parent, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(raw), "\n") || strings.Contains(string(raw), "\n\n") || strings.Count(string(raw), "\n") != 2 {
		t.Fatalf("unexpected line breaks in %q", raw)
	}
}
