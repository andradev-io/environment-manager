package configsrc

import (
	"context"
	"errors"
	"net/url"
)

// Error kinds that Fetch and the key lookups attach to their errors without
// changing the texts (errors.Is matches them); ErrorCode maps them.
var (
	// ErrRedirect: the server answered a redirect (3xx), which is never
	// followed.
	ErrRedirect = errors.New("config server answered a redirect")
	// ErrBadRequest: the server answered another 4xx (not 401, 403 or 404).
	ErrBadRequest = errors.New("config server refused the request")
	// ErrInvalidResponse: the answer was larger than 1 MiB or did not parse.
	ErrInvalidResponse = errors.New("config server answer is not usable")
	// errServerStatus: the server answered 5xx (inside an *Unavailable).
	errServerStatus = errors.New("config server failed")
)

// kinded is err with an error kind errors.Is matches; its text and its
// Unwrap chain are err's.
type kinded struct {
	err  error
	kind error
}

func (e *kinded) Error() string        { return e.err.Error() }
func (e *kinded) Unwrap() error        { return e.err }
func (e *kinded) Is(target error) bool { return target == e.kind }

func withKind(err, kind error) error { return &kinded{err: err, kind: kind} }

// keyStoreError is a credential-store read that failed or did not answer in
// time; its text is fixed and it unwraps to the cause.
type keyStoreError struct {
	msg string
	err error
}

func (e *keyStoreError) Error() string { return e.msg }
func (e *keyStoreError) Unwrap() error { return e.err }

// ErrorCode maps Fetch and key lookup errors to ErrorCodes; "" for nil and
// for context.Canceled. Remote calls RecordFetch only when err == nil or
// ErrorCode(err) != "", so a cancellation is never recorded as a success.
//
// The mapping: ErrNoKey and ErrEnvKeyUntrusted (nothing stored, and
// $ENVMGR_CONFIG_API_KEY may not go to this server) no_key; a credential-store error or a lookup that
// timed out key_store_error; ErrAuth (401, 403) unauthorized; ErrNotFound
// (404) not_found; another 4xx bad_request; a 3xx redirect_refused; an
// Unavailable 5xx server_error, a deadline timeout, any other transport
// failure unreachable; an answer over 1 MiB or one that does not parse (and
// anything else) invalid_response.
func ErrorCode(err error) string {
	var (
		ks *keyStoreError
		un *Unavailable
		ue *url.Error
	)
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return ""
	case errors.Is(err, ErrNoKey), errors.Is(err, ErrEnvKeyUntrusted):
		return "no_key"
	case errors.As(err, &ks):
		return "key_store_error"
	case errors.Is(err, ErrAuth):
		return "unauthorized"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrBadRequest):
		return "bad_request"
	case errors.Is(err, ErrRedirect):
		return "redirect_refused"
	case errors.As(err, &un):
		switch {
		case errors.Is(err, errServerStatus):
			return "server_error"
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ue) && ue.Timeout():
			return "timeout"
		}
		return "unreachable"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "invalid_response"
}

// LookupErrorCode is ErrorCode for the error of a key lookup: ErrNoKey and
// ErrEnvKeyUntrusted no_key, a cancellation "", and every other failure key_store_error (a
// lookup that gave up, whatever its cause, is the credential store's).
func LookupErrorCode(err error) string {
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return ""
	case errors.Is(err, ErrNoKey), errors.Is(err, ErrEnvKeyUntrusted):
		return "no_key"
	}
	return "key_store_error"
}
