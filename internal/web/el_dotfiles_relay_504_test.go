package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// The two 504 answers of the dotfiles routes, through the real relay with
// the hub's real waits (no fake relay error):
//
//   - not_delivered: a machine that was online when the pull was asked but
//     never polled again; the hub withdraws the job after its queue wait
//     (30 s). Nothing ran, so no operation.failed; the pull is audited with
//     the hub's dotfiles text.
//   - timeout: a status the child took but never answered; the hub gives up
//     at the status run timeout (30 s). A read reports nothing and is not
//     audited.
//
// Both run at once, so the test takes about 30 seconds; -short skips it.
func TestDotfilesRelay504ThroughTheRealRelay(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the hub's 30-second dotfiles queue and run timeouts")
	}
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	cred := e.enroll(t, "brief", remote.RoleReadWrite, true)
	// One poll makes "brief" online; it never polls again.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://local/v1/agent/poll", nil)
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := (&http.Client{Transport: &localTransport{handler: e.hub.PublicHandler()}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	waitOnline(t, e.hub, "brief")

	release := e.child.hold()
	t.Cleanup(release)

	var wg sync.WaitGroup
	var pull, status *httptest.ResponseRecorder
	start := time.Now()
	wg.Add(2)
	go func() {
		defer wg.Done()
		pull = e.serve(dfRequest(t, http.MethodPost, dfPath("brief", "pull"), e.sess, "", map[string]any{}, nil))
	}()
	go func() {
		defer wg.Done()
		status = e.serve(dfRequest(t, http.MethodPost, dfPath("kid", "status"), e.sess, "", map[string]any{}, nil))
	}()
	wg.Wait()
	release()
	if took := time.Since(start); took < 25*time.Second {
		t.Fatalf("answered after %v, before the hub's waits", took)
	}

	notDelivered := remote.DotfilesErrorText(dotfilesCodeNotDelivered)
	dfWantError(t, "pull never taken", pull, http.StatusGatewayTimeout, dotfilesCodeNotDelivered, notDelivered)
	dfWantError(t, "status never answered", status, http.StatusGatewayTimeout, "timeout", remote.DotfilesErrorText("timeout"))

	entries := dfAudit(t, e.dir)
	if len(entries) != 1 {
		t.Fatalf("audit entries %+v, want the pull alone", entries)
	}
	if a := entries[0]; a.Op != "dotfiles.pull" || a.Machine != "brief" || a.Result != "error" || a.Error != notDelivered {
		t.Fatalf("audit entry %+v", a)
	}
	for _, ev := range e.events() {
		if ev.name == "operation.failed" {
			t.Fatalf("an event for a job that never ran or only read: %+v", ev)
		}
	}
	if n := e.child.count(remote.OpDotfilesStatus); n != 1 {
		t.Fatalf("kid was handed %d status jobs, want 1", n)
	}
	if s := e.hubLog.String() + e.webLog.String(); strings.Contains(s, dfChildText) {
		t.Fatal("child text reached a log")
	}
}
