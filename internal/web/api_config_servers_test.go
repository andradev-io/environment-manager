package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
)

const savedServersPath = "/api/v1/config-servers"

func (e *srcEnv) savedServers(t *testing.T) string {
	t.Helper()
	rec := e.do(t, http.MethodGet, savedServersPath, e.sess, "", nil, nil)
	hdlWant(t, "list", rec, http.StatusOK)
	return strings.TrimSpace(rec.Body.String())
}

func (e *srcEnv) putServer(t *testing.T, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodPut, savedServersPath+"/"+target, e.sess, "", body, nil)
}

func savedErr(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return b.Error
}

func TestSavedConfigServers(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	if got := e.savedServers(t); got != `{"servers":[]}` {
		t.Fatalf("empty list: %s", got)
	}
	hdlWant(t, "create", e.putServer(t, "work?create=1", map[string]any{"url": "https://w.example"}), http.StatusOK)
	hdlWant(t, "create default", e.putServer(t, "home?create=1", map[string]any{"url": srcServer, "default": true}), http.StatusOK)
	want := `{"servers":[{"name":"home","url":"` + srcServer + `","default":true},{"name":"work","url":"https://w.example","default":false}]}`
	if got := e.savedServers(t); got != want {
		t.Fatalf("list: %s", got)
	}
	if le := hdlLastEntry(t, e.dir); le.Op != "config-servers.create" || le.Target != "home" || le.Server != srcServer || le.Result != "ok" {
		t.Fatalf("audit %+v", le)
	}

	// A create never replaces.
	rec := e.putServer(t, "home?create=1", map[string]any{"url": "https://other.example"})
	hdlWant(t, "create again", rec, http.StatusConflict)
	if savedErr(t, rec) != "config server already exists" || e.savedServers(t) != want {
		t.Fatalf("a refused create changed the list: %s", e.savedServers(t))
	}

	// default left out keeps it, true moves it, false clears it only from
	// the server that has it.
	hdlWant(t, "edit", e.putServer(t, "home", map[string]any{"url": "https://h2.example"}), http.StatusOK)
	hdlWant(t, "not default", e.putServer(t, "work", map[string]any{"url": "https://w.example", "default": false}), http.StatusOK)
	if got := e.savedServers(t); !strings.Contains(got, `"url":"https://h2.example","default":true`) {
		t.Fatalf("after an edit: %s", got)
	}
	hdlWant(t, "move default", e.putServer(t, "work", map[string]any{"url": "https://w.example", "default": true}), http.StatusOK)
	if got := e.savedServers(t); strings.Count(got, `"default":true`) != 1 || !strings.Contains(got, `"url":"https://w.example","default":true`) {
		t.Fatalf("after the default moved: %s", got)
	}

	// Deleting the default leaves none; the audit keeps the URL.
	hdlWant(t, "delete", e.do(t, http.MethodDelete, savedServersPath+"/work", e.sess, "", nil, nil), http.StatusOK)
	if le := hdlLastEntry(t, e.dir); le.Op != "config-servers.delete" || le.Target != "work" || le.Server != "https://w.example" {
		t.Fatalf("audit %+v", le)
	}
	if got := e.savedServers(t); got != `{"servers":[{"name":"home","url":"https://h2.example","default":false}]}` {
		t.Fatalf("after the delete: %s", got)
	}
	rec = e.do(t, http.MethodDelete, savedServersPath+"/work", e.sess, "", nil, nil)
	hdlWant(t, "delete again", rec, http.StatusNotFound)

	// No machine heard of any of it, and the CLI's own list was not made.
	if n := len(e.kid.received()); n != 0 {
		t.Fatalf("%d jobs were sent to the machine", n)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.dir), "config-servers.json")); !os.IsNotExist(err) {
		t.Fatalf("the CLI's list: %v", err)
	}
}

// Every refused input answers its fixed text, stores nothing and writes no
// audit line. The URL is held to the attach rule, as sent.
func TestSavedConfigServerInput(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	for _, c := range []struct {
		what, target string
		body         any
		text         string
	}{
		{"name", "a.b", map[string]any{"url": srcServer}, savedServerTextName},
		{"long name", strings.Repeat("a", 65), map[string]any{"url": srcServer}, savedServerTextName},
		{"no url", "a", map[string]any{}, savedServerTextURL},
		{"length", "a", map[string]any{"url": "https://" + strings.Repeat("a", 256)}, attachTextLength},
		{"unicode", "a", map[string]any{"url": "https://b\u00fccher.example"}, attachTextASCII},
		{"user info", "a", map[string]any{"url": "https://u:p@h.example"}, attachTextURL},
		{"query", "a", map[string]any{"url": "https://h.example?key=1"}, attachTextURL},
		{"plain http", "a", map[string]any{"url": "http://h.example"}, attachTextURL},
		{"trailing slash", "a", map[string]any{"url": "https://h.example/"}, attachTextGrammar},
		{"unknown field", "a", map[string]any{"url": srcServer, "apiKey": "k"}, "invalid request body"},
	} {
		rec := e.putServer(t, c.target, c.body)
		if rec.Code != http.StatusBadRequest || savedErr(t, rec) != c.text {
			t.Errorf("%s: %d %s, want 400 %q", c.what, rec.Code, rec.Body, c.text)
		}
	}
	if got := e.savedServers(t); got != `{"servers":[]}` || e.auditCount(t) != 0 {
		t.Fatalf("refused input left %s and %d audit lines", got, e.auditCount(t))
	}
}

// Reads take a read token; writes take no token at all, and a session write
// needs the CSRF token.
func TestSavedConfigServerAccess(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	var scopes []string
	for s := range admin.ValidScopes {
		scopes = append(scopes, s)
	}
	all := newToken(t, e.dir, "all", scopes)
	read := newToken(t, e.dir, "read", []string{"read"})
	body := map[string]any{"url": srcServer}
	hdlWant(t, "token read", e.do(t, http.MethodGet, savedServersPath, nil, read, nil, nil), http.StatusOK)
	hdlWant(t, "token put", e.do(t, http.MethodPut, savedServersPath+"/a", nil, all, body, nil), http.StatusForbidden)
	hdlWant(t, "token delete", e.do(t, http.MethodDelete, savedServersPath+"/a", nil, all, nil, nil), http.StatusForbidden)
	hdlWant(t, "nobody", e.do(t, http.MethodGet, savedServersPath, nil, "", nil, nil), http.StatusUnauthorized)
	if got := e.savedServers(t); got != `{"servers":[]}` {
		t.Fatalf("a token write stored %s", got)
	}
}

func TestSavedConfigServersLimitAndConcurrency(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	var wg sync.WaitGroup
	errs := make([]error, maxSavedServers+3)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = updateSavedServers(e.dir, func(s *savedServers) error {
				if len(s.Servers) >= maxSavedServers {
					return errSavedServersFull
				}
				s.Servers[fmt.Sprintf("s%d", i)] = savedServer{URL: srcServer}
				return nil
			})
		}()
	}
	wg.Wait()
	refused := 0
	for _, err := range errs {
		if err == errSavedServersFull {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(e.savedServers(t), `"name"`); n != maxSavedServers || refused != 3 {
		t.Fatalf("%d stored, %d refused", n, refused)
	}
	rec := e.putServer(t, "one-more", map[string]any{"url": srcServer})
	if rec.Code != http.StatusBadRequest || savedErr(t, rec) != "at most 50 config servers can be saved" {
		t.Fatalf("over the limit: %d %s", rec.Code, rec.Body)
	}
}

// A file broken by hand answers 500 without its content, and no write
// replaces it.
func TestSavedConfigServersBrokenFile(t *testing.T) {
	for what, content := range map[string]string{
		"not json": `{"servers":`,
		"bad url":  `{"servers":{"a":{"url":"https://u:secret@h.example"}}}`,
		"bad name": `{"servers":{"a b":{"url":"https://h.example"}}}`,
	} {
		e := newSrcEnv(t, srcOpts{})
		p := filepath.Join(e.dir, "config-servers.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, rec := range []*httptest.ResponseRecorder{
			e.do(t, http.MethodGet, savedServersPath, e.sess, "", nil, nil),
			e.putServer(t, "x", map[string]any{"url": srcServer}),
		} {
			if rec.Code != http.StatusInternalServerError || savedErr(t, rec) != "internal error" {
				t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
			}
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != content {
			t.Errorf("%s: the file changed: %q %v", what, b, err)
		}
		if strings.Contains(e.webLog.String(), "secret") {
			t.Errorf("%s: the log holds the URL", what)
		}
	}
}
