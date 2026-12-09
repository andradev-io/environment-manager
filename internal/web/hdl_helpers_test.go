package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// Helpers of the webhandlers fix-round tests (hdl_*_test.go). They keep to
// this package's own handler code and the admin/remote APIs, so the tests
// do not depend on helpers other work packages own.

// hdlNewToken creates an API token in parentDir through the store (the REST
// endpoint is session-only) and returns its plaintext.
func hdlNewToken(t *testing.T, parentDir, name string, scopes ...string) string {
	t.Helper()
	plain, _, err := admin.CreateToken(parentDir, name, scopes, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("CreateToken %s: %v", name, err)
	}
	return plain
}

// hdlDo sends one request to handler: as the admin session (cookies and
// CSRF header) when sess is set, with "Authorization: Bearer token" when
// token is set, always from the same client IP.
func hdlDo(t *testing.T, handler http.Handler, method, path string, sess *admin.Session, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader = bytes.NewReader(nil)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, reader)
	r.Header.Set("Content-Type", "application/json")
	if sess != nil {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: sess.CSRFToken})
		r.Header.Set("X-CSRF-Token", sess.CSRFToken)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.RemoteAddr = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	return rec
}

// hdlWant fails the test unless rec has the wanted status.
func hdlWant(t *testing.T, what string, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("%s: got %d, want %d: %s", what, rec.Code, status, rec.Body.String())
	}
}

// hdlErrorText returns the "error" field of a JSON error body.
func hdlErrorText(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body %q: %v", rec.Body.String(), err)
	}
	return body.Error
}

// hdlAuditFiles lists the audit files of parentDir: the current file first,
// then the rotated ones.
func hdlAuditFiles(t *testing.T, parentDir string) []string {
	t.Helper()
	rotated, err := filepath.Glob(filepath.Join(parentDir, "audit-*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{}
	if _, err := os.Stat(filepath.Join(parentDir, "audit.jsonl")); err == nil {
		files = append(files, filepath.Join(parentDir, "audit.jsonl"))
	}
	return append(files, rotated...)
}

// hdlAuditRaw returns every audit file of parentDir concatenated.
func hdlAuditRaw(t *testing.T, parentDir string) string {
	t.Helper()
	var b strings.Builder
	for _, f := range hdlAuditFiles(t, parentDir) {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
	}
	return b.String()
}

// hdlAuditEntries parses the current audit file, oldest first.
func hdlAuditEntries(t *testing.T, parentDir string) []auditEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parentDir, "audit.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []auditEntry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var e auditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("bad audit line %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

// hdlLastEntry returns the newest audit entry of parentDir.
func hdlLastEntry(t *testing.T, parentDir string) auditEntry {
	t.Helper()
	entries := hdlAuditEntries(t, parentDir)
	if len(entries) == 0 {
		t.Fatal("no audit entry")
	}
	return entries[len(entries)-1]
}
