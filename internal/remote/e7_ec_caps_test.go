package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	capsAllow = `{"cap":"dotfiles","allowed":true}`
	capsDeny  = `{"cap":"dotfiles","allowed":false}`
)

// capsRec posts body to /v1/agent/caps as kid and returns the whole answer.
// It never stops the test, so it may run in another goroutine.
func (d *dfHub) capsRec(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/caps", strings.NewReader(body))
	req.RemoteAddr = "192.0.2.20:4242"
	req.Header.Set("Authorization", "Bearer "+d.cred)
	rr := httptest.NewRecorder()
	d.h.PublicHandler().ServeHTTP(rr, req)
	return rr
}

func (d *dfHub) agentsFile(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(d.st.Dir(), agentsFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// holdStateLock makes the state lock look held by another parent command
// until the test ends.
func (d *dfHub) holdStateLock(t *testing.T) {
	t.Helper()
	lock := filepath.Join(d.st.Dir(), lockFile)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(lock) })
}

// An announcement that changes nothing (an allow of a held mirror, a deny
// of an absent one) is answered from a read that takes no state lock: with
// the lock held by another command it is answered at once, agents.json is
// not written and nothing is logged.
func TestUnchangedAnnouncementTakesNoStateLock(t *testing.T) {
	for _, c := range []struct {
		mirror bool
		body   string
	}{{true, capsAllow}, {false, capsDeny}} {
		d := newDotfilesHub(t, dfOpts{mirror: c.mirror})
		before := d.agentsFile(t)
		d.holdStateLock(t)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- d.capsRec(c.body) }()
		select {
		case rr := <-done:
			if rr.Code != http.StatusNoContent {
				t.Fatalf("%s: HTTP %d %s", c.body, rr.Code, rr.Body.String())
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: an unchanged announcement waited for the state lock", c.body)
		}
		if !bytes.Equal(before, d.agentsFile(t)) {
			t.Fatalf("%s: agents.json was written", c.body)
		}
		if strings.Contains(d.logs.String(), "on the machine") {
			t.Fatalf("%s: an unchanged announcement was logged:\n%s", c.body, d.logs.String())
		}
	}
}

// Announcements that change the mirror have a per-machine budget: four at
// once, then one per capsChangeEvery; beyond it 429 with Retry-After and
// nothing written. Unchanged announcements are not counted, and another
// machine has its own budget.
func TestChangingAnnouncementsHaveABudget(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	toggle := func(i int) string {
		if i%2 == 0 {
			return capsAllow
		}
		return capsDeny
	}
	for i := range capsChangeBurst {
		if rr := d.capsRec(toggle(i)); rr.Code != http.StatusNoContent {
			t.Fatalf("change %d: HTTP %d", i, rr.Code)
		}
	}
	before := d.agentsFile(t)
	logged := d.logs.String()
	rr := d.capsRec(toggle(capsChangeBurst))
	if rr.Code != http.StatusTooManyRequests || rr.Header().Get("Retry-After") != "16" {
		t.Fatalf("a change over the budget: HTTP %d, Retry-After %q", rr.Code, rr.Header().Get("Retry-After"))
	}
	if !bytes.Equal(before, d.agentsFile(t)) || d.logs.String() != logged {
		t.Fatal("a change over the budget was written or logged")
	}
	if rr := d.capsRec(toggle(capsChangeBurst - 1)); rr.Code != http.StatusNoContent {
		t.Fatalf("an unchanged announcement over the budget: HTTP %d", rr.Code)
	}
	d.clock.add(capsChangeEvery)
	if rr := d.capsRec(toggle(capsChangeBurst)); rr.Code != http.StatusNoContent {
		t.Fatalf("a change after capsChangeEvery: HTTP %d", rr.Code)
	}
	if !HasCap(d.agentCaps(t), CapDotfiles) {
		t.Fatal("the change after the wait was not recorded")
	}

	secret, _, err := d.st.CreateInvite("kid2", RoleReadWrite, time.Hour, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	_, cred2, err := d.st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if code := d.caps(cred2, "192.0.2.21", capsAllow); code != http.StatusNoContent {
		t.Fatalf("another machine: HTTP %d", code)
	}
}

// A not_granted answer to a job the machine was handed before it announced
// its allowance again keeps the mirror: the answer is older than the allow
// the child may be recording right now, and dropping the mirror would make
// the child's next reconcile remove that fresh allowance. A not_granted
// answer to a job handed over after the announcement still drops it.
func TestLateNotGrantedKeepsAFreshAllow(t *testing.T) {
	for _, announce := range [][]string{
		{capsAllow},           // the mirror was set: an unchanged allow
		{capsDeny, capsAllow}, // taken back and allowed again
	} {
		d := newDotfilesHub(t, dfOpts{mirror: true})
		d.connect()
		ch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
		pj := d.take(t)
		for _, body := range announce {
			if rr := d.capsRec(body); rr.Code != http.StatusNoContent {
				t.Fatalf("%s: HTTP %d", body, rr.Code)
			}
		}
		if code := d.answer(pj.job.ID, Result{Code: CodeNotGranted, Error: dfSentinel}); code != http.StatusNoContent {
			t.Fatalf("late answer: HTTP %d", code)
		}
		if r := got(t, ch); r.err != nil || r.res.Code != CodeNotGranted {
			t.Fatalf("late answer relayed as %+v %v", r.res, r.err)
		}
		if !HasCap(d.agentCaps(t), CapDotfiles) {
			t.Fatalf("%v: a not_granted answer to a job handed over before the allow dropped the mirror", announce)
		}
		if !strings.Contains(d.logs.String(), "the dotfiles mirror is kept") {
			t.Fatalf("log:\n%s", d.logs.String())
		}

		ch, _, _ = d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
		pj = d.take(t)
		if code := d.answer(pj.job.ID, Result{Code: CodeNotGranted}); code != http.StatusNoContent {
			t.Fatalf("answer: HTTP %d", code)
		}
		if r := got(t, ch); r.err != nil || r.res.Code != CodeNotGranted {
			t.Fatalf("answer relayed as %+v %v", r.res, r.err)
		}
		if HasCap(d.agentCaps(t), CapDotfiles) {
			t.Fatalf("%v: a not_granted answer to a job handed over after the allow kept the mirror", announce)
		}
		d.noChildText(t, dfSentinel)
	}
}

// An announcement whose change cannot be read or recorded after the request
// was authenticated (agents.json broken since, the state lock held by
// another command) is answered 503 with Retry-After: never 401, which the
// child takes as a revocation, and never 500. Nothing changes.
func TestCapsAnnouncementUnavailable(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	path := filepath.Join(d.st.Dir(), agentsFile)
	good := d.agentsFile(t)
	if err := writeFileAtomic(path, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/caps", strings.NewReader(capsAllow))
	rr := httptest.NewRecorder()
	d.h.agentCaps(rr, req, d.rec) // authenticated before the file broke
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("unreadable agents.json: HTTP %d, Retry-After %q", rr.Code, rr.Header().Get("Retry-After"))
	}
	if err := writeFileAtomic(path, good); err != nil {
		t.Fatal(err)
	}

	d.holdStateLock(t)
	start := time.Now()
	rr = d.capsRec(capsAllow) // a change: it waits for the lock, then gives up
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("state lock held: HTTP %d, Retry-After %q", rr.Code, rr.Header().Get("Retry-After"))
	}
	if time.Since(start) < lockWait/2 {
		t.Fatal("the change did not wait for the state lock")
	}
	if HasCap(d.agentCaps(t), CapDotfiles) {
		t.Fatal("a change that could not be recorded changed the mirror")
	}
	var e errorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &e); err != nil || e.Error != "the parent cannot record the change right now; try again later" {
		t.Fatalf("answer %q: the fixed text only, never the error", rr.Body.String())
	}
}
