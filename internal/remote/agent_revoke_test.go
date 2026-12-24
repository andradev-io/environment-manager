package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// scriptedParent answers a child's pings, polls and result posts from a
// script: each request takes the next status of its route, and the last one
// repeats. It records every request as "<route> <status>", in order, the ids
// of the jobs its polls handed out and every result post.
type scriptedParent struct {
	srv *httptest.Server
	// job is what a poll answered 200 hands out: the JSON members of a job
	// besides its id. Set before the server starts, never changed.
	job string
	mu  sync.Mutex
	// pingBody is what a ping answered 200 carries ("" for the default,
	// which lists no caps); setPing changes it.
	pingBody string
	script   map[string][]int
	seen     []string
	handed   []string       // ids of the jobs handed out, in order
	posted   []postedResult // every result post, in order
}

// postedResult is one result post a scriptedParent received: the job id of
// its path, its body and the status it was answered with.
type postedResult struct {
	id     string
	body   string
	status int
}

// newScriptedParent returns a scripted parent whose polls hand out a list.
func newScriptedParent(t *testing.T, script map[string][]int) *scriptedParent {
	t.Helper()
	return newScriptedParentJob(t, script, `"op":"list"`)
}

// newScriptedParentJob returns a scripted parent whose polls hand out job.
func newScriptedParentJob(t *testing.T, script map[string][]int, job string) *scriptedParent {
	t.Helper()
	sp := &scriptedParent{script: script, job: job}
	// answer takes the next status of route and records the request; a poll
	// answered 200 hands out a new job, and a result post (id, body) is kept.
	answer := func(route string, w http.ResponseWriter, post *postedResult) {
		sp.mu.Lock()
		steps := sp.script[route]
		status := steps[0]
		if len(steps) > 1 {
			sp.script[route] = steps[1:]
		}
		sp.seen = append(sp.seen, fmt.Sprintf("%s %d", route, status))
		id := ""
		if route == "poll" && status != http.StatusUnauthorized && status != http.StatusNoContent {
			id = randomID(16)
			sp.handed = append(sp.handed, id)
		}
		if post != nil {
			post.status = status
			sp.posted = append(sp.posted, *post)
		}
		pingBody := sp.pingBody
		if pingBody == "" {
			pingBody = `{"name":"kid","role":"rw","parent":"scripted"}`
		}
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
			_, _ = io.WriteString(w, pingBody)
		case route == "poll":
			_, _ = io.WriteString(w, `{"id":"`+id+`",`+sp.job+`}`)
		default:
			w.WriteHeader(status)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/ping", func(w http.ResponseWriter, r *http.Request) { answer("ping", w, nil) })
	mux.HandleFunc("GET /v1/agent/poll", func(w http.ResponseWriter, r *http.Request) { answer("poll", w, nil) })
	mux.HandleFunc("POST /v1/agent/result/{id}", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		answer("result", w, &postedResult{id: r.PathValue("id"), body: string(body)})
	})
	sp.srv = httptest.NewTLSServer(mux)
	t.Cleanup(sp.srv.Close)
	return sp
}

// setPing sets the body a ping answered 200 carries.
func (sp *scriptedParent) setPing(body string) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.pingBody = body
}

// requests returns the requests seen so far.
func (sp *scriptedParent) requests() []string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return append([]string(nil), sp.seen...)
}

// results returns the ids of the jobs handed out and the result posts seen
// so far.
func (sp *scriptedParent) results() (handed []string, posted []postedResult) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return append([]string(nil), sp.handed...), append([]postedResult(nil), sp.posted...)
}

// startsWith fails unless the requests seen so far begin with want.
func (sp *scriptedParent) startsWith(t *testing.T, want ...string) {
	t.Helper()
	if got := sp.requests(); len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("requests %v, want %v first", got, want)
	}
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
// polling (a refused result is posted once more first). The old child
// stopped for good on the first 401.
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
	want := []string{"ping 200", "poll 401", "ping 200", "poll 200", "result 401", "ping 200", "result 204", "poll 204"}
	if got := sp.requests()[:len(want)]; !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %v, want %v first", got, want)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("loop ended with %v after cancel", err)
	}
}

// TestChildPostsRefusedResultOnceMore: the answer to a job the child ran
// (here a write it applied) whose post the parent refused (401) is posted
// once more when the confirming ping passes, so it reaches the parent exactly
// once. The old child dropped it, and the parent reported a write that was
// applied as "no answer before the timeout". A 404 to the second post means
// the parent stopped waiting: dropped quietly, the loop polls on. A second
// refusal is checked again like the first, and the answer is not posted a
// third time.
func TestChildPostsRefusedResultOnceMore(t *testing.T) {
	put := `"op":"put","args":{"profile":"dev","vars":{"API_URL":"https://dev.example"}}`
	cases := []struct {
		name     string
		ping     []int
		result   []int
		want     []string // the requests, in order, from the start
		statuses []int    // of the result posts
		revoked  bool     // the loop ends with ErrRevoked
	}{{
		name:     "taken on the second post",
		ping:     []int{http.StatusOK},
		result:   []int{http.StatusUnauthorized, http.StatusNoContent},
		want:     []string{"ping 200", "poll 200", "result 401", "ping 200", "result 204", "poll 204"},
		statuses: []int{http.StatusUnauthorized, http.StatusNoContent},
	}, {
		name:     "the parent stopped waiting",
		ping:     []int{http.StatusOK},
		result:   []int{http.StatusUnauthorized, http.StatusNotFound},
		want:     []string{"ping 200", "poll 200", "result 401", "ping 200", "result 404", "poll 204"},
		statuses: []int{http.StatusUnauthorized, http.StatusNotFound},
	}, {
		name:     "refused twice, then accepted again",
		ping:     []int{http.StatusOK},
		result:   []int{http.StatusUnauthorized},
		want:     []string{"ping 200", "poll 200", "result 401", "ping 200", "result 401", "ping 200", "poll 204"},
		statuses: []int{http.StatusUnauthorized, http.StatusUnauthorized},
	}, {
		name:     "refused twice, then revoked",
		ping:     []int{http.StatusOK, http.StatusOK, http.StatusUnauthorized},
		result:   []int{http.StatusUnauthorized},
		want:     []string{"ping 200", "poll 200", "result 401", "ping 200", "result 401", "ping 401"},
		statuses: []int{http.StatusUnauthorized, http.StatusUnauthorized},
		revoked:  true,
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sp := newScriptedParentJob(t, map[string][]int{
				"ping":   tc.ping,
				"poll":   {http.StatusOK, http.StatusNoContent},
				"result": tc.result,
			}, put)
			done, cancel := sp.runAgainst(t)
			if tc.revoked {
				select {
				case err := <-done:
					if err != ErrRevoked {
						t.Fatalf("loop ended with %v, want ErrRevoked", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the child kept running after a confirmed revocation")
				}
				if got := sp.requests(); !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("requests %v, want %v", got, tc.want)
				}
			} else {
				waitFor(t, func() bool { return sp.count("poll 204") >= 2 })
				cancel()
				if err := <-done; err != nil {
					t.Fatalf("loop ended with %v after cancel", err)
				}
				sp.startsWith(t, tc.want...)
			}

			handed, posted := sp.results()
			if len(handed) != 1 {
				t.Fatalf("%d jobs handed out, want 1", len(handed))
			}
			statuses := make([]int, len(posted))
			for i, p := range posted {
				statuses[i] = p.status
				if p.id != handed[0] {
					t.Fatalf("result posted for job %q, the poll handed out %q", p.id, handed[0])
				}
				if p.body != posted[0].body {
					t.Fatalf("result post %d differs from the first: %s, then %s", i, posted[0].body, p.body)
				}
			}
			if !reflect.DeepEqual(statuses, tc.statuses) {
				t.Fatalf("result posts answered %v, want %v", statuses, tc.statuses)
			}
			var res Result
			if err := json.Unmarshal([]byte(posted[0].body), &res); err != nil || !res.OK {
				t.Fatalf("posted result %s (%v), want the applied put", posted[0].body, err)
			}
		})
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

// TestRefusedConnectPingKeepsTheAllowance: when the ping that opens a
// connection is refused once and passes on the re-check, the local
// allowances are narrowed to the caps of the ping that passed. A dotfiles
// allowance the parent still lists stays; the refused ping's answer is empty
// and, taken instead, would drop it. A re-check whose caps lack dotfiles
// still drops it (the parent took the mirror away).
func TestRefusedConnectPingKeepsTheAllowance(t *testing.T) {
	for _, tc := range []struct {
		name, caps string
		keep       bool
	}{
		{name: "the parent still lists dotfiles", caps: `["inventory","dotfiles"]`, keep: true},
		{name: "the parent no longer lists dotfiles", caps: `["inventory"]`, keep: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp := newScriptedParent(t, map[string][]int{
				"ping": {http.StatusUnauthorized, http.StatusOK},
				"poll": {http.StatusNoContent},
			})
			sp.setPing(`{"name":"kid","role":"rw","parent":"scripted","caps":` + tc.caps + `}`)
			sum := sha256.Sum256(sp.srv.Certificate().Raw)
			b := &Binding{Parent: "scripted", Addr: sp.srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]),
				Credential: strings.Repeat("a", 64), Name: "kid", Role: RoleReadWrite,
				Allowed: []LocalAllowance{{Cap: CapDotfiles, Since: time.Now().Add(-time.Hour).UTC()}}}
			dir := filepath.Join(t.TempDir(), "agent")
			if err := SaveBinding(dir, b); err != nil {
				t.Fatal(err)
			}
			a, err := NewAgent(b, &profile.Store{Dir: t.TempDir()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			a.BindingDir = dir
			a.MaxBackoff = 100 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx) }()
			waitFor(t, func() bool { return sp.count("poll 204") >= 1 })
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("loop ended with %v after cancel", err)
			}
			if got, want := sp.requests()[:2], []string{"ping 401", "ping 200"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("requests %v, want %v first", got, want)
			}
			cur, err := LoadBinding(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := cur.Allows(CapDotfiles); got != tc.keep {
				t.Fatalf("dotfiles allowance kept %v, want %v (allowed %+v)", got, tc.keep, cur.Allowed)
			}
		})
	}
}
