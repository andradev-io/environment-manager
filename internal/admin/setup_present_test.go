package admin

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Review finding (gate review, finding 4): AdminPresent reads presence
// before taking the lock. A finish publishing in between (and marking the
// admin seen) used to make it log "admin credentials removed; all panel
// sessions ended" and answer false. It now reads again under the lock.
func TestSetupAdminPresentRaceIsNoRemoval(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSetup(SetupOptions{Dir: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	s.SetLogger(log.New(&buf, "", 0))
	s.TakeCode()
	gate := make(chan struct{})
	readDone := make(chan struct{})
	calls := 0 // only the AdminPresent goroutine calls present
	s.present = func(d string) bool {
		calls++
		if calls == 1 {
			p := CredsPresent(d) // false: no admin yet
			close(readDone)
			<-gate
			return p
		}
		return CredsPresent(d)
	}
	res := make(chan bool)
	go func() { res <- s.AdminPresent() }()
	<-readDone
	// Meanwhile a finish publishes and marks the admin seen.
	if _, _, err := InitCreds(dir, "vini", "testpassword123"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.sawAdmin = true
	s.closeLocked(reasonAdminExists)
	s.mu.Unlock()
	close(gate)
	if got := <-res; !got {
		t.Error("AdminPresent answered false while the admin was just created")
	}
	if strings.Contains(buf.String(), "removed") {
		t.Errorf("spurious removal line while the admin was just created: %q", buf.String())
	}
}

// A real removal is still logged once and answered false.
func TestSetupAdminPresentRemovalLoggedOnce(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSetup(SetupOptions{Dir: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	s.SetLogger(log.New(&buf, "", 0))
	if _, _, err := InitCreds(dir, "vini", "testpassword123"); err != nil {
		t.Fatal(err)
	}
	if !s.AdminPresent() {
		t.Fatal("the admin was not seen")
	}
	if err := os.Remove(filepath.Join(dir, credsFile)); err != nil {
		t.Fatal(err)
	}
	if s.AdminPresent() || s.AdminPresent() {
		t.Fatal("a removed admin answered present")
	}
	if n := strings.Count(buf.String(), "admin setup: admin credentials removed; all panel sessions ended"); n != 1 {
		t.Fatalf("%d removal lines:\n%s", n, buf.String())
	}
}
