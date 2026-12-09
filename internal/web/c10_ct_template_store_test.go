package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// C10 fix round, package ct: how templates.json is written (#31, #35).

// c10ctTemplateRequest builds a template route request in e's session (the
// request is served on another goroutine, which must not call t).
func c10ctTemplateRequest(t *testing.T, e *phaseCEnv, method, path string, body any) *http.Request {
	t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
	r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
	r.Header.Set("X-CSRF-Token", e.sess.CSRFToken)
	return r
}

// c10ctTemplateNames returns the names of the stored templates.
func c10ctTemplateNames(t *testing.T, e *phaseCEnv) []string {
	t.Helper()
	m, err := templatesFor(e.parent).list()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// c10ctSaveTemplate creates template name with one variable.
func c10ctSaveTemplate(t *testing.T, e *phaseCEnv, name string) {
	t.Helper()
	rec := e.req(t, http.MethodPut, "/api/v1/templates/"+name+"?create=1", authFull,
		map[string]any{"vars": map[string]string{"A": c10ctTemplateValue}})
	if rec.Code != http.StatusOK {
		t.Fatalf("save %s: %s", name, c10ctAnswer(t, rec))
	}
}

// #31: on Windows a file another process holds open cannot be replaced at
// that instant. A template save or delete made while something (a backup or
// scan tool, an editor, a second hub reading it) holds templates.json open
// for a moment waits that moment out, as the hub's other state files do,
// instead of answering 500.
func TestC10TemplateWritesWaitOutABriefHold(t *testing.T) {
	e := newPhaseCEnv(t)
	c10ctSaveTemplate(t, e, "base")
	for _, c := range []struct {
		what   string
		method string
		path   string
		body   any
		want   []string
	}{
		{"save", http.MethodPut, "/api/v1/templates/other?create=1",
			map[string]any{"vars": map[string]string{"B": c10ctTemplateValue}}, []string{"base", "other"}},
		{"delete", http.MethodDelete, "/api/v1/templates/other", nil, []string{"base"}},
	} {
		f, err := os.Open(filepath.Join(e.parent, "templates.json"))
		if err != nil {
			t.Fatal(err)
		}
		released := make(chan struct{})
		go func() {
			time.Sleep(150 * time.Millisecond)
			f.Close()
			close(released)
		}()
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, c10ctTemplateRequest(t, e, c.method, c.path, c.body))
		<-released
		if rec.Code != http.StatusOK {
			t.Fatalf("%s while templates.json was held open: %s", c.what, c10ctAnswer(t, rec))
		}
		if got := c10ctTemplateNames(t, e); !slices.Equal(got, c.want) {
			t.Fatalf("after the %s: templates %q, want %q", c.what, got, c.want)
		}
	}
}

// #35: templates.json is changed under the hub state lock (state.lock), so
// two hubs serving one home (two `parent serve` started together, or one
// starting while the previous one still drains its panel) cannot both read
// the file and then each write back its own change, losing the other's. A
// save or delete waits while another holder has the lock.
func TestC10TemplateWritesTakeTheHubStateLock(t *testing.T) {
	e := newPhaseCEnv(t)
	c10ctSaveTemplate(t, e, "base")
	lock := filepath.Join(e.parent, "state.lock")
	for _, c := range []struct {
		what   string
		method string
		path   string
		body   any
		want   []string
	}{
		{"save", http.MethodPut, "/api/v1/templates/locked?create=1",
			map[string]any{"vars": map[string]string{"B": c10ctTemplateValue}}, []string{"base", "locked"}},
		{"delete", http.MethodDelete, "/api/v1/templates/base", nil, []string{"locked"}},
	} {
		if err := os.WriteFile(lock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r := c10ctTemplateRequest(t, e, c.method, c.path, c.body)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			rec := httptest.NewRecorder()
			e.handler.ServeHTTP(rec, r)
			done <- rec
		}()
		select {
		case rec := <-done:
			os.Remove(lock)
			t.Fatalf("the %s did not wait for the hub state lock: %s", c.what, c10ctAnswer(t, rec))
		case <-time.After(300 * time.Millisecond):
		}
		if got := c10ctTemplateNames(t, e); slices.Equal(got, c.want) {
			t.Fatalf("the %s changed templates.json while the lock was held", c.what)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		var rec *httptest.ResponseRecorder
		select {
		case rec = <-done:
		case <-time.After(15 * time.Second):
			t.Fatalf("the %s did not finish once the lock was free", c.what)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %s", c.what, c10ctAnswer(t, rec))
		}
		if got := c10ctTemplateNames(t, e); !slices.Equal(got, c.want) {
			t.Fatalf("after the %s: templates %q, want %q", c.what, got, c.want)
		}
	}
	c10ctNoTemplateValue(t, e.parent)
}
