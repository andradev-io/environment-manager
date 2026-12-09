package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// scriptedParent answers a child's pings, polls and result posts from a
// script: each request takes the next status of its route, and the last one
// repeats. It records every request as "<route> <status>", in order.
type scriptedParent struct {
	srv    *httptest.Server
	mu     sync.Mutex
	script map[string][]int
	seen   []string
}

func newScriptedParent(t *testing.T, script map[string][]int) *scriptedParent {
	t.Helper()
	sp := &scriptedParent{script: script}
	answer := func(route string, w http.ResponseWriter) {
		sp.mu.Lock()
		steps := sp.script[route]
		status := steps[0]
		if len(steps) > 1 {
			sp.script[route] = steps[1:]
		}
		sp.seen = append(sp.seen, fmt.Sprintf("%s %d", route, status))
		sp.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case status == http.StatusUnauthorized:
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
		case status == http.StatusNoContent:
			time.Sleep(20 * time.Millisecond) // a short long-poll
			w.WriteHeader(status)
		case route == "ping":
			_, _ = io.WriteString(w, `{"name":"kid","role":"rw","parent":"scripted"}`)
		case route == "poll":
			_, _ = io.WriteString(w, `{"id":"`+randomID(16)+`","op":"list"}`)
		default:
			w.WriteHeader(status)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/ping", func(w http.ResponseWriter, r *http.Request) { answer("ping", w) })
	mux.HandleFunc("GET /v1/agent/poll", func(w http.ResponseWriter, r *http.Request) { answer("poll", w) })
	mux.HandleFunc("POST /v1/agent/result/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		answer("result", w)
	})
	sp.srv = httptest.NewTLSServer(mux)
	t.Cleanup(sp.srv.Close)
	return sp
}

// requests returns the requests seen so far.
func (sp *scriptedParent) requests() []string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return append([]string(nil), sp.seen...)
}

// count returns how many of the requests seen so far were want.
func (sp *scriptedParent) count(want string) int {
	n := 0
	for _, s := range sp.requests() {
		if s == want {
			n++
		}
	}
	return n
}

// runAgainst starts the child loop against sp and returns the channel its
// result arrives on, and its cancel function.
func (sp *scriptedParent) runAgainst(t *testing.T) (<-chan error, context.CancelFunc) {
	t.Helper()
	sum := sha256.Sum256(sp.srv.Certificate().Raw)
	b := &Binding{Parent: "scripted", Addr: sp.srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]), Credential: strings.Repeat("a", 64), Name: "kid", Role: RoleReadWrite}
	a, err := NewAgent(b, &profile.Store{Dir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.MaxBackoff = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	return done, cancel
}

// TestChildStopsOnConfirmedRevocation: a refused poll is checked with a ping
// half a second later; refused again, the loop stops with ErrRevoked.
func TestChildStopsOnConfirmedRevocation(t *testing.T) {
	sp := newScriptedParent(t, map[string][]int{
		"ping": {http.StatusOK, http.StatusUnauthorized},
		"poll": {http.StatusUnauthorized},
	})
	start := time.Now()
	done, _ := sp.runAgainst(t)
	select {
	case err := <-done:
		if err != ErrRevoked {
			t.Fatalf("loop ended with %v, want ErrRevoked", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the child kept running after a confirmed revocation")
	}
	if d := time.Since(start); d < revokeConfirmDelay {
		t.Fatalf("stopped after %v, before the confirming ping was due", d)
	}
	if got, want := sp.requests(), []string{"ping 200", "poll 401", "ping 401"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %v, want %v", got, want)
	}
}

// TestChildSurvivesOneRefusal: a single refusal of a poll or of a result post
// is not a revocation when the confirming ping passes: the loop goes on
// polling. The old child stopped for good on the first 401.
func TestChildSurvivesOneRefusal(t *testing.T) {
	sp := newScriptedParent(t, map[string][]int{
		"ping":   {http.StatusOK},
		"poll":   {http.StatusUnauthorized, http.StatusOK, http.StatusNoContent},
		"result": {http.StatusUnauthorized, http.StatusNoContent},
	})
	done, cancel := sp.runAgainst(t)
	waitFor(t, func() bool { return sp.count("poll 204") >= 2 })
	select {
	case err := <-done:
		t.Fatalf("the child stopped after one refusal: %v", err)
	default:
	}
	want := []string{"ping 200", "poll 401", "ping 200", "poll 200", "result 401", "ping 200", "poll 204"}
	if got := sp.requests()[:len(want)]; !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %v, want %v first", got, want)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("loop ended with %v after cancel", err)
	}
}

// TestChildSurvivesOneRefusalOnConnect: the ping that opens a connection is
// checked again too before the child gives up.
func TestChildSurvivesOneRefusalOnConnect(t *testing.T) {
	sp := newScriptedParent(t, map[string][]int{
		"ping": {http.StatusUnauthorized, http.StatusOK},
		"poll": {http.StatusNoContent},
	})
	done, cancel := sp.runAgainst(t)
	waitFor(t, func() bool { return sp.count("poll 204") >= 1 })
	if got, want := sp.requests()[:3], []string{"ping 401", "ping 200", "poll 204"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %v, want %v first", got, want)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("loop ended with %v after cancel", err)
	}
}
