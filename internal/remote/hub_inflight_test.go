package remote

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Close waits for a request the hub is still handling, so nothing writes to
// the parent folder after it returned, and a request that starts later is
// refused.
func TestCloseWaitsForHandlers(t *testing.T) {
	e := startHub(t, nil)
	if !e.rh.handling.begin() {
		t.Fatal("a running hub refuses requests")
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = e.rh.Close()
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while a request was being handled")
	case <-time.After(200 * time.Millisecond):
	}
	e.rh.handling.end()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the last request ended")
	}
	called := false
	rec := httptest.NewRecorder()
	e.rh.handling.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if called || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a request after Close: handled %v, status %d", called, rec.Code)
	}
}

// Both listeners count their requests: an open long-poll is one, and Close
// ends it at once instead of waiting out the poll.
func TestCloseEndsAnOpenPoll(t *testing.T) {
	e := startHub(t, func(cfg *HubConfig) { cfg.PollTimeout = 20 * time.Second })
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	muteChild(t, e, c)
	handling := func() int {
		e.rh.handling.mu.Lock()
		defer e.rh.handling.mu.Unlock()
		return e.rh.handling.n
	}
	waitFor(t, func() bool { return handling() > 0 })
	start := time.Now()
	_ = e.rh.Close()
	if d := time.Since(start); d >= closeHandlersWait || handling() != 0 {
		t.Fatalf("Close took %v and left %d requests", d, handling())
	}
}

// stop gives up on a request that does not end.
func TestInflightStopIsBounded(t *testing.T) {
	f := newInflight()
	f.begin()
	if f.stop(20 * time.Millisecond) {
		t.Fatal("stop reported a request that is still handled as ended")
	}
	f.end()
	if !f.stop(time.Second) {
		t.Fatal("stop after the last request ended")
	}
}
