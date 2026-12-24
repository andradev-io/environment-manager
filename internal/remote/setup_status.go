package remote

import "time"

// SetupHandle is what parent serve needs from the web listener's first-run
// admin setup (phase G, G4): the code to print once, the state for the
// warning, and the channel that closes when setup closes for good. The web
// starter adapts *admin.Setup to it (internal/remote does not import
// internal/admin).
type SetupHandle interface {
	// TakeCode returns the setup code and its expiry once; "" afterwards and
	// when there is no code.
	TakeCode() (code string, expires time.Time)
	// Status returns the setup state as a caller without a setup session
	// sees it.
	Status() SetupView
	// Closed is closed once, when setup closes for good (any reason).
	Closed() <-chan struct{}
}

// SetupView is the setup state: State is "none", "open", "expired",
// "disabled" or "off"; Reason the fixed close text ("" while open).
type SetupView struct {
	State, Reason string
	ExpiresAt     time.Time
	Loopback      bool
}

// Setup returns the web listener's setup handle; nil without a web listener
// or when its starter made none.
func (rh *RunningHub) Setup() SetupHandle {
	if rh == nil || rh.webHandle == nil {
		return nil
	}
	return rh.webHandle.Setup
}
