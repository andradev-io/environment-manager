package remote

import (
	"testing"
	"time"
)

type stubSetupHandle struct{ closed chan struct{} }

func (s stubSetupHandle) TakeCode() (string, time.Time) { return "", time.Time{} }
func (s stubSetupHandle) Status() SetupView             { return SetupView{State: "off"} }
func (s stubSetupHandle) Closed() <-chan struct{}       { return s.closed }

// RunningHub.Setup is nil without a hub, without a web listener and when the
// web starter made no handle, and the starter's handle otherwise.
func TestRunningHubSetup(t *testing.T) {
	var nilHub *RunningHub
	if nilHub.Setup() != nil {
		t.Error("a nil hub has a setup handle")
	}
	if (&RunningHub{}).Setup() != nil {
		t.Error("a hub without a web listener has a setup handle")
	}
	if (&RunningHub{webHandle: &WebServerHandle{}}).Setup() != nil {
		t.Error("a web listener without a handle has a setup handle")
	}
	h := stubSetupHandle{closed: make(chan struct{})}
	got := (&RunningHub{webHandle: &WebServerHandle{Setup: h}}).Setup()
	if got == nil || got.Status().State != "off" || got.Closed() != (<-chan struct{})(h.closed) {
		t.Errorf("setup handle %v, want the starter's", got)
	}
}
