package web

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// Review finding (gate review, finding 2): a login that waits for a
// credential-check slot is checked against the IP and account locks again
// once it has the slot. Before the fix a correct login queued behind the
// failures that locked the account was accepted (and cleared the lock).
func TestGLoginSlotRechecksTheLocks(t *testing.T) {
	e, secret, _ := gLoginEnv(t)
	for i := 0; i < 9; i++ { // one failure short of the account lock
		e.stack.h.limiter.FailAccount(admin.AccountKey)
	}
	release := make(chan struct{})
	var inside, correctChecks atomic.Int64
	prev := loginVerifyPassword
	loginVerifyPassword = func(hash, pw string) (bool, error) {
		if pw == "wrong-password!" {
			inside.Add(1)
			<-release
		} else {
			correctChecks.Add(1)
		}
		return prev(hash, pw)
	}
	prevWait := loginSlotWait
	loginSlotWait = 5 * time.Second
	t.Cleanup(func() { loginVerifyPassword, loginSlotWait = prev, prevWait })

	var wg sync.WaitGroup
	for i := 0; i < loginSlotCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e.coreLogin(t, fmt.Sprintf("10.7.0.%d", i+1), map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"})
		}(i)
	}
	deadline := time.Now().Add(5 * time.Second)
	for inside.Load() < loginSlotCount && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if inside.Load() != loginSlotCount {
		t.Fatalf("%d requests inside the check", inside.Load())
	}
	eventsBefore := len(e.notifier.coreNamed("admin.login_failed"))
	// This request passes the pre-check (the account is not locked yet) and
	// waits for a slot.
	type answer struct {
		code       int
		text       string
		retryAfter string
	}
	got := make(chan answer, 1)
	go func() {
		code := coreTOTPCodeAt(t, secret, time.Now().Unix()/30)
		rec := e.coreLogin(t, "10.7.9.9", map[string]string{"username": gUser, "password": testPassword, "totpCode": code})
		got <- answer{rec.Code, coreErrorOf(rec), rec.Header().Get("Retry-After")}
	}()
	time.Sleep(200 * time.Millisecond)
	close(release) // the four held failures land: the account locks
	wg.Wait()
	if err := e.stack.h.limiter.CheckAccount(admin.AccountKey); err == nil {
		t.Fatal("the account is not locked")
	}
	a := <-got
	if a.code != http.StatusTooManyRequests || a.text == loginSlotsBusyText || a.retryAfter == "" {
		t.Fatalf("login queued past the account lock: %d %q Retry-After %q", a.code, a.text, a.retryAfter)
	}
	if n := correctChecks.Load(); n != 0 {
		t.Fatalf("the queued login evaluated credentials past the lock (%d checks)", n)
	}
	// The account stays locked (no success cleared it), the slot was freed
	// and the re-check refusal fired no event.
	if err := e.stack.h.limiter.CheckAccount(admin.AccountKey); err == nil {
		t.Fatal("the lock was cleared")
	}
	if n := len(e.stack.h.loginSlots); n != 0 {
		t.Fatalf("%d slots still taken", n)
	}
	for _, ev := range e.notifier.coreNamed("admin.login_failed")[eventsBefore:] {
		if ev.fields["ip"] == "10.7.9.9" {
			t.Fatal("the re-check refusal fired an event")
		}
	}
}
