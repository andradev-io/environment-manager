package remote

import (
	"net/http"
	"sync"
	"time"
)

// closeHandlersWait bounds how long RunningHub.Close waits for the requests
// being handled once their connections are cut.
const closeHandlersWait = 5 * time.Second

// inflight counts the requests a hub's child and admin listeners are
// handling. http.Server.Close cuts the connections but does not wait for
// the handlers, and one that is storing a child's upload would still write
// to the parent folder after the hub said it was closed.
type inflight struct {
	mu     sync.Mutex
	n      int
	closed bool
	idle   chan struct{} // closed when closed is set and n is 0
}

func newInflight() *inflight { return &inflight{idle: make(chan struct{})} }

// begin counts a request; false once stop was called.
func (f *inflight) begin() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.n++
	return true
}

// end ends a request that begin counted.
func (f *inflight) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n--; f.closed && f.n == 0 {
		close(f.idle)
	}
}

// stop refuses every later request and waits, at most wait, until the
// counted ones ended. It reports whether they did.
func (f *inflight) stop(wait time.Duration) bool {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		if f.n == 0 {
			close(f.idle)
		}
	}
	f.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-f.idle:
		return true
	case <-timer.C:
		return false
	}
}

// wrap counts the requests h handles.
func (f *inflight) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.begin() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		defer f.end()
		h.ServeHTTP(w, r)
	})
}
