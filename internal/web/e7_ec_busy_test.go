package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// A machine whose job queue is full answers a write with 409 busy and the
// neutral text, not the dotfiles one: no dotfiles change runs there. The
// refusal is audited as busy; the writes the queue took still run.
func TestFullQueueAnswersTheNeutralBusyText(t *testing.T) {
	e := coreNewEnv(t)
	a := coreStartAgent(t, e, "kid", true)
	body := coreJSON(t, setVarRequest{Variable: "A", Value: "1"})
	set := func() *httptest.ResponseRecorder {
		r := coreRequest(http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", body, nil)
		return e.coreServe(coreFrom(e.coreWithSession(r), "127.0.0.1"))
	}
	results := make(chan *httptest.ResponseRecorder, 10)
	go func() { results <- set() }()
	select {
	case <-a.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the child never got the first write")
	}
	// The child holds the first write and polls no more: eight writes fill
	// its queue and the ninth is refused at once.
	for range 9 {
		go func() { results <- set() }()
	}
	var refused *httptest.ResponseRecorder
	select {
	case refused = <-results:
	case <-time.After(10 * time.Second):
		t.Fatal("no write was refused")
	}
	hdlWant(t, "a write to a full queue", refused, http.StatusConflict)
	if got := hdlErrorText(t, refused); got != hdlBusyText || got == remote.DotfilesErrorText(codeBusy) {
		t.Fatalf("a write to a full queue: error %q, want %q", got, hdlBusyText)
	}
	close(a.gate)
	for range 9 {
		select {
		case rec := <-results:
			if rec.Code == http.StatusConflict {
				t.Fatalf("a second write was refused: %s", rec.Body.String())
			}
		case <-time.After(15 * time.Second):
			t.Fatal("a queued write never answered")
		}
	}
	busy := 0
	for _, entry := range hdlAuditEntries(t, e.dir) {
		if entry.Op == "profiles.set" && entry.Result == "error" && entry.Error == "busy" {
			busy++
		}
	}
	if busy != 1 {
		t.Fatalf("%d busy audit lines, want 1", busy)
	}
}
