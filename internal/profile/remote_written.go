package profile

import (
	"errors"
	"fmt"
)

// ErrRemoteWritten matches a *RemoteWrittenError with errors.Is.
var ErrRemoteWritten = errors.New("profile was written from another machine")

// RemoteWrittenError refuses a secret reference in a profile marked
// RemoteWritten. Its variables (a URL, HTTPS_PROXY, NODE_OPTIONS, PATH...)
// and hosts entries were chosen on another machine and could send the secret
// there; the user must review them and accept (SetSecretAccepted).
type RemoteWrittenError struct{ Profile string }

func (e *RemoteWrittenError) Error() string {
	return fmt.Sprintf("profile %q was written from another machine (by a parent, or pulled from a child), so its values were chosen there; a secret reference is not added to it until you review and accept them", e.Profile)
}

// Is makes errors.Is(err, ErrRemoteWritten) true.
func (e *RemoteWrittenError) Is(target error) bool { return target == ErrRemoteWritten }
