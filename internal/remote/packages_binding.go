package remote

import (
	"errors"
	"io/fs"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The binding side of package requests (admin panel phase F, sections 3, 5
// and 11 of the design note): which binding this machine has now, whether the
// person at this machine allowed a local capability for it, and the request
// store of the agent folder, wired to that binding. The agent (its executor
// and report loop), `envmgr packages pending` and its subcommands, `envmgr
// agent deny packages`, the TUI and the tray use them, so every writer sweeps
// against the same binding.
//
// CurrentBindingID and AllowedNow take no lock: parent.json is replaced
// atomically, so a read needs none. They may therefore run while the
// request-store lock is held; the lock order of section 2 is about the binding
// lock, which they never take. Their errors are fixed texts that name no path;
// the cause stays reachable with errors.Is and errors.As.

// bindingReadError is a failure to read this machine's binding, with a fixed
// text: the cause (a file error names the path) is Unwrap's.
type bindingReadError struct {
	text string
	err  error
}

func (e *bindingReadError) Error() string { return e.text }
func (e *bindingReadError) Unwrap() error { return e.err }

// pathFreeBindingError replaces err, a LoadBinding error other than
// ErrNotBound, with a fixed text: a file that could not be read (a file
// error), or one that is not a valid binding (anything else LoadBinding
// refuses).
func pathFreeBindingError(err error) error {
	if errors.As(err, new(*fs.PathError)) {
		return &bindingReadError{"this machine's parent binding (parent.json in the agent folder) cannot be read", err}
	}
	return &bindingReadError{"this machine's parent binding (parent.json in the agent folder) is malformed; run `envmgr agent leave` and join again", err}
}

// CurrentBindingID returns the binding id (pkgrequest.BindingIDOf of its
// credential, never the credential) of the binding in dir, the agent folder,
// read again now. It is "" with no error when this machine has no binding
// (ErrNotBound; also for an empty dir, which names no folder). Any other
// failure is returned as an error, never as "": a moment when parent.json
// cannot be read must not look like a binding change, which would cancel
// every open request (binding_changed) in the store's sweep. With an error the
// id is "", so a caller checks the error first.
func CurrentBindingID(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	b, err := LoadBinding(dir)
	if errors.Is(err, ErrNotBound) {
		return "", nil
	}
	if err != nil {
		return "", pathFreeBindingError(err)
	}
	return pkgrequest.BindingIDOf(b.Credential), nil
}

// AllowedNow reports whether the person at this machine allowed the local
// capability c (one of LocalCaps) for the binding with credential: parent.json
// in dir, read again now, must hold that credential and an entry for c in its
// allowances, so an allowance of an older binding or of another capability
// never passes. It is the check the agent's Target.Allowance makes for every
// dotfiles and packages job, with the same rules: an empty dir or credential,
// no binding, another credential or no entry give false; a parent.json that
// cannot be read or is malformed is an error (the caller refuses then too),
// whose text names no path. `envmgr packages pending approve` checks it again
// before it runs anything.
func AllowedNow(dir, credential, c string) (bool, error) {
	ok, err := allowedNow(dir, credential, c)
	if err != nil {
		return false, pathFreeBindingError(err)
	}
	return ok, nil
}

// PackagesStore is the package request store of the agent folder dir (the
// folder of parent.json, AgentDir: pkgrequest.Store.Dir holds the request
// file and its locks beside the binding). Its BindingID is CurrentBindingID of
// the same folder, read again for every write, so a request of another
// binding, or of any when there is none, is cancelled (binding_changed) by
// the next sweep, while a binding that cannot be read makes the write fail
// with nothing written. Its clock is time.Now.
func PackagesStore(dir string) *pkgrequest.Store {
	return &pkgrequest.Store{
		Dir:       dir,
		BindingID: func() (string, error) { return CurrentBindingID(dir) },
		Now:       time.Now,
	}
}
