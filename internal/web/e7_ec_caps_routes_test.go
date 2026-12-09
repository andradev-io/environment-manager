package web

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// No web or token route can add a capability to a machine. A capability
// reaches an agent record only through an invite and its enrollment (the
// parent CLI and the child's join) or through the child's own announcement
// on the child listener (POST /v1/agent/caps, SetLocalCap); the panel can
// only remove one. So: the one /api/v1 route about grants is the DELETE of
// grant removal, closed to tokens; no route names caps; and no non-test
// source of this package calls what adds a capability, while RemoveAgentCap
// is called only by grant removal.
func TestNoWebRouteAddsACapability(t *testing.T) {
	e := coreNewEnv(t)
	for _, pattern := range e.stack.routes.patterns {
		method, path, _ := strings.Cut(pattern, " ")
		if strings.Contains(path, "/caps") || strings.Contains(path, "/allow") {
			t.Fatalf("route %q names a capability", pattern)
		}
		if strings.Contains(path, "/grants") {
			if pattern != "DELETE /api/v1/machines/{machine}/grants/{cap}" {
				t.Fatalf("route %q touches grants and is not the removal", pattern)
			}
			if rule, ok := apiRouteRules[pattern]; !ok || rule.scope != scopeNever {
				t.Fatalf("grant removal %q is open to tokens: %+v", pattern, rule)
			}
			if method != http.MethodDelete {
				t.Fatalf("grant route %q is not a DELETE", pattern)
			}
		}
	}
	if _, ok := apiRouteRules["DELETE /api/v1/machines/{machine}/grants/{cap}"]; !ok {
		t.Fatal("the grant removal route has no rule")
	}

	adders := map[string]bool{"SetLocalCap": true, "CreateInvite": true, "Enroll": true, "AnnounceLocalCap": true, "AllowLocalCap": true}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	removers := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if adders[sel.Sel.Name] {
				t.Errorf("%s: calls %s, which adds a capability", fset.Position(call.Pos()), sel.Sel.Name)
			}
			if sel.Sel.Name == "RemoveAgentCap" {
				removers[name]++
			}
			return true
		})
	}
	if len(removers) != 1 || removers["api_grants.go"] != 1 {
		t.Fatalf("RemoveAgentCap is called from %v, want grant removal (api_grants.go) only", removers)
	}
}

// The web listener does not serve the child API: an announcement of the
// dotfiles allowance sent to it with a child's credential never reaches the
// hub (agents.json untouched, the mirror not set, no hub log line), and
// neither does any other child route, enrollment or the loopback admin API.
// The listener answers every such path 404 with no body of the hub's and no
// panel page.
func TestWebListenerDoesNotServeAgentCaps(t *testing.T) {
	e := coreNewEnv(t)
	secret, _, err := e.hub.State().CreateInvite("kid", remote.RoleReadWrite, time.Hour, remote.CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := e.hub.State().Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	agentsPath := filepath.Join(e.dir, "agents.json")
	before, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/agent/caps", `{"cap":"dotfiles","allowed":true}`},
		{http.MethodGet, "/v1/agent/ping", ""},
		{http.MethodGet, "/v1/agent/poll", ""},
		{http.MethodPost, "/v1/agent/inventory", `{}`},
		{http.MethodPost, "/v1/agent/leave", ""},
		{http.MethodPost, "/v1/agent/result/0123456789abcdef", `{"ok":true}`},
		{http.MethodPost, "/v1/agent/packages/report", `{}`},
		{http.MethodGet, "/v1/agent/", ""},
		{http.MethodGet, "/v1/agent/anything/else", ""},
		{http.MethodPost, "/v1/enroll", `{"secret":"x"}`},
		{http.MethodGet, "/v1/", ""},
		{http.MethodGet, "/admin/v1/agents", ""},
		{http.MethodPost, "/admin/v1/relay", `{}`},
	} {
		var body []byte
		if c.body != "" {
			body = []byte(c.body)
		}
		r := coreFrom(coreWithToken(coreRequest(c.method, c.path, body, nil), cred), "127.0.0.1")
		rec := e.coreServe(r)
		if rec.Code != http.StatusNotFound || strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s %s on the web listener: HTTP %d %q, want 404 without the panel's page", c.method, c.path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	// The panel itself is still served, at the root and on its own routes.
	for _, p := range []string{"/", "/machines/kid"} {
		rec := e.coreServe(coreFrom(coreRequest(http.MethodGet, p, nil, nil), "127.0.0.1"))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: HTTP %d, want the panel", p, rec.Code)
		}
	}
	// No poll or ping reached the hub: the machine never came online.
	statuses, err := e.hub.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range statuses {
		if s.Online {
			t.Fatalf("%s is online after requests to the web listener", s.Name)
		}
	}
	after, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a request to the web listener changed agents.json")
	}
	rec, err := e.hub.State().Agent("kid")
	if err != nil || remote.HasCap(rec.Caps, remote.CapDotfiles) {
		t.Fatalf("kid after the requests: %+v %v", rec, err)
	}
}
