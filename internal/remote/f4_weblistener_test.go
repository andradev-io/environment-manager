package remote_test

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/web"
)

// Test group 9: the report route is served on the child listener only. The
// web listener (the admin panel's handler) answers 404 (or its page) for
// POST /v1/agent/packages/report, with a valid credential, and changes
// nothing; the child listener serves it (a bad body is its 400). The page is
// accepted because the panel's handler (internal/web, spaHandler) answers
// every path it does not route with index.html, as phase E's test of the
// other /v1/agent routes on the web listener accepts too: what matters is
// that no report is read, which the unchanged mirror and the `{}` body (a
// 400 wherever the route is served) show.
func TestF4ReportRouteNotOnTheWebListener(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "parent")
	st := remote.NewHubState(dir)
	hub, err := remote.NewHub(remote.HubConfig{State: st, Logger: log.New(io.Discard, "", 0), OfflineAfter: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := st.CreateInvite("kid", remote.RoleReadWrite, time.Hour, remote.CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	rec, cred, err := st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLocalCap(rec, remote.CapPackages, true); err != nil {
		t.Fatal(err)
	}
	draft, err := hub.CreatePackagesDraft("kid", pkgrequest.Spec{Groups: []string{"base"}}, "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(dir, "package-requests.json")
	before, err := os.ReadFile(mirror)
	if err != nil {
		t.Fatal(err)
	}
	sessions := admin.NewSessionManager()
	webHandler := web.NewHandler(hub, sessions, func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }, dir, log.New(io.Discard, "", 0))

	body := `{"requestId":"` + draft.ID + `","rev":1,"state":"planning","reason":"","approved":false}`
	post := func(h http.Handler, b string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, remote.PathPackagesReport, strings.NewReader(b))
		req.RemoteAddr = "127.0.0.1:5555"
		req.Header.Set("Authorization", "Bearer "+cred)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	for _, b := range []string{body, `{}`} {
		rr := post(webHandler, b)
		page := rr.Code == http.StatusOK && strings.HasPrefix(rr.Header().Get("Content-Type"), "text/html")
		if rr.Code != http.StatusNotFound && !page {
			t.Fatalf("the web listener answered %d %q", rr.Code, rr.Header().Get("Content-Type"))
		}
	}
	if rr := post(hub.PublicHandler(), `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("the child listener answered %d to a bad report", rr.Code)
	}
	after, err := os.ReadFile(mirror)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a request to the web listener changed the mirror")
	}
	if v, err := hub.PackagesRequest("kid", draft.ID, nil); err != nil || v.State != pkgrequest.StateHeld {
		t.Fatalf("draft after the requests: %+v %v", v, err)
	}
}
