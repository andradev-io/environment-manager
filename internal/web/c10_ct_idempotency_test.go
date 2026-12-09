package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// C10 fix round, package ct: a fan-out's answer and the Idempotency-Key
// cache (#34).

// c10ctFanoutDelete sends POST /api/v1/fanout/delete {tags: [fleet], profile:
// p} in the panel's session with Idempotency-Key key.
func c10ctFanoutDelete(t *testing.T, e *coreEnv, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := coreJSON(t, map[string]any{"tags": []string{"fleet"}, "profile": "p"})
	return e.coreServe(e.coreWithSession(coreRequest(http.MethodPost, "/api/v1/fanout/delete", body,
		map[string]string{idempotencyKeyHeader: key})))
}

// c10ctHasProfile reports whether a child's store holds profile name.
func c10ctHasProfile(t *testing.T, s *profile.Store, name string) bool {
	t.Helper()
	_, err := s.Get(name)
	return err == nil
}

// c10ctTagFleet tags machine with fleet.
func c10ctTagFleet(t *testing.T, e *coreEnv, machine string) {
	t.Helper()
	if err := e.hub.State().SetTags(machine, []string{"fleet"}); err != nil {
		t.Fatal(err)
	}
}

// #34: a fan-out answers 200 with one result per machine whatever happened
// on them. When no machine took the change, the answer is not kept for its
// Idempotency-Key, so a retry with the same key runs the fan-out again
// (here, after the cause was fixed, it succeeds) instead of replaying the
// failure for 24 hours.
func TestC10FanoutWithoutSuccessIsNotKept(t *testing.T) {
	t.Run("every machine failed", func(t *testing.T) {
		e := coreNewEnv(t)
		kid := coreStartAgent(t, e, "kid", false)
		c10ctTagFleet(t, e, "kid")
		first := c10ctFanoutDelete(t, e, "del-1")
		if first.Code != http.StatusOK {
			t.Fatalf("first: %s", c10ctAnswer(t, first))
		}
		if res := c10ctResults(t, first.Body.Bytes()); len(res) != 1 || res[0].OK || res[0].Skipped {
			t.Fatalf("first results %+v, want kid refused (no profile p)", res)
		}
		if err := kid.store.SetVar("p", "A", "seeded"); err != nil {
			t.Fatal(err)
		}
		retry := c10ctFanoutDelete(t, e, "del-1")
		if retry.Header().Get(idempotencyReplayedHeader) != "" {
			t.Fatal("the failed fan-out was kept and replayed")
		}
		if res := c10ctResults(t, retry.Body.Bytes()); retry.Code != http.StatusOK || len(res) != 1 || !res[0].OK {
			t.Fatalf("retry: %d %+v, want kid ok", retry.Code, res)
		}
		if c10ctHasProfile(t, kid.store, "p") {
			t.Fatal("the retry did not run: kid still has profile p")
		}
		if n := kid.jobs.Load(); n != 2 {
			t.Fatalf("kid ran %d jobs, want 2", n)
		}
	})
	t.Run("no machine matched", func(t *testing.T) {
		e := coreNewEnv(t)
		kid := coreStartAgent(t, e, "kid", false)
		if err := kid.store.SetVar("p", "A", "seeded"); err != nil {
			t.Fatal(err)
		}
		first := c10ctFanoutDelete(t, e, "del-2")
		if res := c10ctResults(t, first.Body.Bytes()); first.Code != http.StatusOK || len(res) != 0 {
			t.Fatalf("first: %d %+v, want 200 and no machine", first.Code, res)
		}
		c10ctTagFleet(t, e, "kid")
		retry := c10ctFanoutDelete(t, e, "del-2")
		if retry.Header().Get(idempotencyReplayedHeader) != "" {
			t.Fatal("the fan-out that reached no machine was kept and replayed")
		}
		if res := c10ctResults(t, retry.Body.Bytes()); len(res) != 1 || !res[0].OK {
			t.Fatalf("retry results %+v, want kid ok", res)
		}
		if c10ctHasProfile(t, kid.store, "p") {
			t.Fatal("the retry did not run: kid still has profile p")
		}
	})
}

// #34: a fan-out that changed at least one machine is kept like any other
// 2xx answer: a retry with the same key replays it and changes nothing,
// even where a machine had failed (that one needs a new key, or a
// single-machine write).
func TestC10FanoutWithASuccessIsKept(t *testing.T) {
	e := coreNewEnv(t)
	ok := coreStartAgent(t, e, "kid1", false)
	failed := coreStartAgent(t, e, "kid2", false)
	c10ctTagFleet(t, e, "kid1")
	c10ctTagFleet(t, e, "kid2")
	if err := ok.store.SetVar("p", "A", "seeded"); err != nil {
		t.Fatal(err)
	}
	first := c10ctFanoutDelete(t, e, "del-3")
	res := c10ctResults(t, first.Body.Bytes())
	if first.Code != http.StatusOK || len(res) != 2 || !res[0].OK || res[1].OK {
		t.Fatalf("first: %d %+v, want kid1 ok and kid2 refused", first.Code, res)
	}
	if err := failed.store.SetVar("p", "A", "seeded"); err != nil {
		t.Fatal(err)
	}
	retry := c10ctFanoutDelete(t, e, "del-3")
	if retry.Header().Get(idempotencyReplayedHeader) != "true" || retry.Body.String() != first.Body.String() {
		t.Fatalf("retry: %d replayed=%q, want the kept answer", retry.Code, retry.Header().Get(idempotencyReplayedHeader))
	}
	if !c10ctHasProfile(t, failed.store, "p") {
		t.Fatal("the replayed fan-out ran again on kid2")
	}
	if n1, n2 := ok.jobs.Load(), failed.jobs.Load(); n1 != 1 || n2 != 1 {
		t.Fatalf("jobs kid1=%d kid2=%d, want 1 each", n1, n2)
	}
}

// #34, the layer: a 2xx answer whose handler called idemDoNotKeep frees its
// key (a retry runs again; nothing is held), while the same answer without
// the call is kept and replayed. Without a key the call does nothing.
func TestC10IdempotencyDoNotKeepSignal(t *testing.T) {
	notKept := coreNewHarness(idemCache, func(w http.ResponseWriter, r *http.Request) {
		idemDoNotKeep(r)
		coreCreatedJSON(w, r)
	})
	for i := 1; i <= 2; i++ {
		rec := notKept.coreSend(http.MethodPost, "/w", `{"a":1}`, "k1", "alice")
		if rec.Code != http.StatusCreated || rec.Header().Get(idempotencyReplayedHeader) != "" {
			t.Fatalf("send %d: %d replayed=%q", i, rec.Code, rec.Header().Get(idempotencyReplayedHeader))
		}
	}
	if got := notKept.runs.Load(); got != 2 {
		t.Fatalf("handler ran %d times, want 2", got)
	}
	if keys, done := coreCacheCounts(notKept.cache); keys != 0 || done != 0 {
		t.Fatalf("cache holds %d keys (%d done), want none", keys, done)
	}
	if rec := notKept.coreSend(http.MethodPost, "/w", `{"a":1}`, "", "alice"); rec.Code != http.StatusCreated {
		t.Fatalf("without a key: %d", rec.Code)
	}
	kept := coreNewHarness(idemCache, coreCreatedJSON)
	kept.coreSend(http.MethodPost, "/w", `{"a":1}`, "k1", "alice")
	if rec := kept.coreSend(http.MethodPost, "/w", `{"a":1}`, "k1", "alice"); rec.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("an answer without the signal was not replayed")
	}
	if got := kept.runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}
