package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// setupRepeatFinish starts a second finish of c's session (a double
// click) while the first one's create is held, and reports its answer.
func setupRepeatFinish(c *setupClient) <-chan *httptest.ResponseRecorder {
	cc := &setupClient{e: c.e, ip: c.ip, origin: c.origin, cookies: map[string]string{}}
	for k, v := range c.cookies {
		cc.cookies[k] = v
	}
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() { out <- cc.finish(true) }()
	return out
}

// Review finding (gate review, finding 3): another creator wins while this
// session's create runs; a double click reaching the gate (admin present)
// must not answer 200 signInRequired for this session's username: it waits
// for the outcome and gets the 404 every setup path answers once an admin
// exists, and the first finish answers 409 admin_exists.
func TestSetupDoubleFinishWhileAnotherCreatorWins(t *testing.T) {
	prev := setupCreateCreds
	t.Cleanup(func() { setupCreateCreds = prev })
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.toCodes(t, "vini")
	published := make(chan struct{})
	release := make(chan struct{})
	setupCreateCreds = func(dir string, cr *admin.AdminCreds) error {
		if _, _, err := admin.InitCreds(dir, "intruder", "testpassword123"); err != nil {
			t.Error(err)
		}
		close(published)
		<-release
		return prev(dir, cr)
	}
	first := setupRepeatFinish(c)
	<-published
	second := setupRepeatFinish(c)
	select {
	case rec := <-second:
		t.Fatalf("the repeated finish answered before the first finish ended: %d %s", rec.Code, rec.Body.String())
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	expectStatus(t, <-first, http.StatusConflict, "admin_exists")
	if rec := <-second; rec.Code != http.StatusNotFound {
		t.Fatalf("repeated finish after another creator won: %d %s", rec.Code, rec.Body.String())
	}
	if n := len(e.notifier.coreNamed(eventAdminCreated)); n != 0 {
		t.Errorf("%d admin.created events", n)
	}
}

// The same double click while this session's create wins: the repeat waits
// at the gate and gets 200 signInRequired with this session's username.
func TestSetupDoubleFinishAtTheGateWhileTheCreateWins(t *testing.T) {
	prev := setupCreateCreds
	t.Cleanup(func() { setupCreateCreds = prev })
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.toCodes(t, "vini")
	published := make(chan struct{})
	release := make(chan struct{})
	setupCreateCreds = func(dir string, cr *admin.AdminCreds) error {
		err := prev(dir, cr) // published: the gate now sees an admin
		close(published)
		<-release
		return err
	}
	first := setupRepeatFinish(c)
	<-published
	second := setupRepeatFinish(c)
	select {
	case rec := <-second:
		t.Fatalf("the repeated finish answered before the first finish ended: %d %s", rec.Code, rec.Body.String())
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if rec := <-first; rec.Code != http.StatusOK || setupBody(t, rec)["csrfToken"] == nil {
		t.Fatalf("first finish: %d %s", rec.Code, rec.Body.String())
	}
	rec := <-second
	if m := setupBody(t, rec); rec.Code != http.StatusOK || m["signInRequired"] != true || m["username"] != "vini" {
		t.Fatalf("repeated finish: %d %s", rec.Code, rec.Body.String())
	}
}
