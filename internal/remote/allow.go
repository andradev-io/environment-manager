package remote

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The child-local allowances (admin panel phase E, section 2 of the design
// note). A local capability (LocalCaps: dotfiles) is consent given by the
// person at this machine, never by a hub, a panel, a token or an invite:
// `envmgr agent allow <cap>` announces it to the parent first and records it
// in agent/parent.json (Binding.Allowed) only after the parent's 204, under
// the binding lock and only for the credential the announce used.
// `envmgr agent deny <cap>` removes it locally first and then tells the
// parent. The running agent narrows (never widens) the local allowances to
// what its parent still lists (reconcile), and checks the file again for
// every dotfiles job (allowanceSettled).
//
// Every read-modify-write of parent.json runs under <agent dir>/parent.lock
// (lockBinding), an operating system lock that is never held across a
// network call and only for one read and one write of the file. Under the
// lock the file is read again: nothing is ever written from an in-memory
// binding. An allow also holds <agent dir>/parent.allow.lock from before its
// announce until its write: the parent relays dotfiles jobs as soon as it
// took the announce, and a job that reads the file before the allowance is
// in it waits for the allow (allowanceSettled) instead of answering
// not_granted, which would make the parent drop its mirror and the next
// reconcile the allowance itself.

// LocalAllowance is one child-local grant in parent.json: the capability
// (one of LocalCaps) and when the person at this machine allowed it (the
// time after the parent's 204).
type LocalAllowance struct {
	Cap   string    `json:"cap"`
	Since time.Time `json:"since"`
}

// bindingLockFile is the lock of parent.json, in the same folder. It is
// never removed.
const bindingLockFile = "parent.lock"

// allowLockFile is held by an allow from before it announces the allowance
// until it has written it (or failed), in the same folder. Only allows take
// it for good; a dotfiles job only looks at it (allowanceSettled). It is
// never removed.
const allowLockFile = "parent.allow.lock"

// How long the binding lock is waited for. allow, deny and reconcile wait the
// short time (a busy lock fails them, or skips the reconcile round); join and
// leave wait longer because their network part has already happened.
var (
	bindingLockWait     = 2 * time.Second
	bindingLockWaitLong = 10 * time.Second
)

// allowSettleWait is how long a dotfiles job waits for an allow under way
// (allowanceSettled). A job reaches this machine only once the parent took
// the announce, so the allow has its binding lock wait (bindingLockWait) and
// one write of the file left.
var allowSettleWait = 3 * time.Second

var (
	// ErrBindingBusy means the binding lock stayed busy for the whole wait;
	// nothing was written. The errors of join and leave in that case match it
	// too, with their own message.
	ErrBindingBusy = errors.New("another envmgr is changing this machine's parent binding; try again")
	// ErrBindingChanged means parent.json no longer holds the credential an
	// allow announced to (a leave or a new join came in between); nothing was
	// written.
	ErrBindingChanged = errors.New("the parent binding changed meanwhile; run allow again")
	// ErrParentTooOld means the parent does not know /v1/agent/caps (it
	// answered 404); nothing was written.
	ErrParentTooOld = errors.New("the parent runs an older envmgr; update it first")
	// ErrTooManyAllowanceChanges means the parent refused the announcement
	// because this machine changed its allowance too often (its budget of
	// allowance changes answered 429); nothing was recorded there.
	ErrTooManyAllowanceChanges = errors.New("the parent refused: too many allowance changes; try again in a minute")
	// errAllowUnderway means an allow of this machine still held the allow
	// lock after allowSettleWait; the dotfiles job is answered locked.
	errAllowUnderway = errors.New("an `envmgr agent allow` on this machine did not finish in time")
)

// bindingBusyError is ErrBindingBusy with the message of the step that met
// the busy lock (join, leave).
type bindingBusyError struct{ msg string }

func (e *bindingBusyError) Error() string        { return e.msg }
func (e *bindingBusyError) Is(target error) bool { return target == ErrBindingBusy }

// errUnknownLocalCap refuses a capability that is not a local one.
func errUnknownLocalCap(c string) error {
	return fmt.Errorf("unknown capability %q: only %v can be allowed or denied on this machine", c, LocalCaps)
}

// lockBinding takes the binding lock of the agent folder dir, waiting up to
// wait while another process holds it (ErrBindingBusy after that). With
// create it makes dir (0700) first (join); without, a missing dir is
// ErrNotBound and nothing is created.
func lockBinding(dir string, wait time.Duration, create bool) (unlock func(), err error) {
	return lockAgentFile(dir, bindingLockFile, wait, create)
}

// lockAgentFile is lockBinding for the lock file name in the agent folder.
func lockAgentFile(dir, name string, wait time.Duration, create bool) (unlock func(), err error) {
	if dir == "" {
		return nil, ErrNotBound
	}
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	} else if fi, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotBound
	} else if err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dir)
	}
	unlock, err = filelock.TryLockFor(filepath.Join(dir, name), wait)
	if errors.Is(err, filelock.ErrBusy) {
		return nil, ErrBindingBusy
	}
	return unlock, err
}

// sameCredential compares two credentials in constant time.
func sameCredential(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Allows reports whether the person at this machine allowed the local
// capability c for this binding.
func (b *Binding) Allows(c string) bool {
	_, ok := b.Allowance(c)
	return ok
}

// Allowance returns the local allowance of c, if there is one.
func (b *Binding) Allowance(c string) (LocalAllowance, bool) {
	if b == nil || !IsLocalCap(c) {
		return LocalAllowance{}, false
	}
	for _, al := range b.Allowed {
		if al.Cap == c {
			return al, true
		}
	}
	return LocalAllowance{}, false
}

// setAllowance records c with since, replacing an earlier entry for it.
func (b *Binding) setAllowance(c string, since time.Time) LocalAllowance {
	al := LocalAllowance{Cap: c, Since: since}
	out := []LocalAllowance{al}
	for _, x := range b.Allowed {
		if x.Cap != c {
			out = append(out, x)
		}
	}
	b.Allowed = out
	return al
}

// dropAllowance removes the entries for c for which drop is true (every
// entry for c when drop is nil) and reports whether it removed any.
func (b *Binding) dropAllowance(c string, drop func(LocalAllowance) bool) bool {
	var keep []LocalAllowance
	removed := false
	for _, al := range b.Allowed {
		if al.Cap == c && (drop == nil || drop(al)) {
			removed = true
			continue
		}
		keep = append(keep, al)
	}
	b.Allowed = keep
	return removed
}

// UnmarshalJSON reads a binding as parent.json holds it. Of "allowed", only
// the entries of this envmgr's own capabilities (LocalCaps) go to Allowed,
// and of those only the first per capability: it alone ever counted, so a
// later one is dropped (a deny that removed the first must not bring a later
// one back), and a first one that cannot be read counts as no allowance.
// Every other entry (a capability this envmgr does not know, a newer
// envmgr's) is ignored, not treated as a malformed file, and kept aside as
// it was read: MarshalJSON writes it back unchanged, every field of it
// included, so a rewrite of parent.json by this envmgr (allow, deny, the
// reconcile) never drops what a newer one recorded. Such an entry is never
// evaluated.
func (b *Binding) UnmarshalJSON(data []byte) error {
	type plain Binding // the fields without these methods
	var in struct {
		plain
		Allowed []json.RawMessage `json:"allowed,omitempty"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		var kind *json.UnmarshalTypeError
		if errors.As(err, &kind) { // name the field as Binding's, not as this wrapper's
			kind.Struct, kind.Field = "Binding", strings.TrimPrefix(kind.Field, "plain.")
		}
		return err
	}
	*b = Binding(in.plain)
	b.Allowed, b.otherAllowed = nil, nil
	seen := map[string]bool{}
	for _, e := range in.Allowed {
		var head struct {
			Cap string `json:"cap"`
		}
		if json.Unmarshal(e, &head) != nil || !IsLocalCap(head.Cap) {
			b.otherAllowed = append(b.otherAllowed, e)
			continue
		}
		if seen[head.Cap] {
			continue
		}
		seen[head.Cap] = true
		var al LocalAllowance
		if json.Unmarshal(e, &al) == nil {
			b.Allowed = append(b.Allowed, al)
		}
	}
	return nil
}

// MarshalJSON writes a binding as parent.json holds it: "allowed" is Allowed
// followed by the entries UnmarshalJSON kept aside, as they were read.
func (b Binding) MarshalJSON() ([]byte, error) {
	type plain Binding
	out := struct {
		plain
		Allowed []json.RawMessage `json:"allowed,omitempty"`
	}{plain: plain(b)}
	for _, al := range b.Allowed {
		e, err := json.Marshal(al)
		if err != nil {
			return nil, err
		}
		out.Allowed = append(out.Allowed, e)
	}
	out.Allowed = append(out.Allowed, b.otherAllowed...)
	return json.Marshal(out)
}

// capAnnouncement is the body of POST /v1/agent/caps.
type capAnnouncement struct {
	Cap     string `json:"cap"`
	Allowed bool   `json:"allowed"`
}

// AnnounceLocalCap tells the parent over the binding's pinned TLS whether
// the person at this machine allows the local capability c: POST
// /v1/agent/caps. Only a 204 is success. A 404 (a parent older than phase E)
// is ErrParentTooOld, a 401 ErrRevoked, a 429 (the parent's budget of
// allowance changes per machine) ErrTooManyAllowanceChanges, whatever text
// the parent sent; any other answer is an *APIError whose Message, the
// parent's own text, is escaped and capped (hubText), and a network error is
// returned as it is.
func (a *Agent) AnnounceLocalCap(ctx context.Context, c string, allowed bool) error {
	if !IsLocalCap(c) {
		return errUnknownLocalCap(c)
	}
	status, err := doJSON(ctx, a.http, http.MethodPost, a.url("/v1/agent/caps"), a.b.Credential, capAnnouncement{Cap: c, Allowed: allowed}, nil)
	switch StatusOf(err) {
	case http.StatusUnauthorized:
		return ErrRevoked
	case http.StatusNotFound:
		return ErrParentTooOld
	case http.StatusTooManyRequests:
		// Not APIError's 429 text, which speaks of failed logins.
		return ErrTooManyAllowanceChanges
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return &APIError{Status: ae.Status, Message: hubText(ae.Message)}
	}
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("unexpected answer from the parent (HTTP %d)", status)
	}
	return nil
}

// maxHubTextBytes caps the parent's own text in an error of
// AnnounceLocalCap; allow and deny show it to the person at this machine.
const maxHubTextBytes = 256

// hubText is the parent's free text s made safe to show: control and format
// characters and invalid UTF-8 escaped (dotfiles.Printable), and at most
// maxHubTextBytes, cut between characters (never inside an escape) and
// ending in "..." when cut.
func hubText(s string) string {
	if p := dotfiles.Printable(s); len(p) <= maxHubTextBytes {
		return p
	}
	const more = "..."
	var b strings.Builder
	for i := 0; i < len(s); {
		_, n := utf8.DecodeRuneInString(s[i:])
		part := dotfiles.Printable(s[i : i+n])
		if b.Len()+len(part) > maxHubTextBytes-len(more) {
			break
		}
		b.WriteString(part)
		i += n
	}
	return b.String() + more
}

// AllowLocalCap is the second half of `envmgr agent allow <cap>`, after the
// disclosure and the person's yes: it announces the allowance to the parent
// of b (the binding the command loaded from dir and showed) and, only on the
// parent's 204, takes the binding lock, reads parent.json again and records
// the allowance with Since the time after the 204, only when the file still
// holds b's credential (else ErrBindingChanged). Nothing is written when the
// announce fails (ErrParentTooOld, ErrRevoked, a network error) or the lock
// stays busy (ErrBindingBusy). From before the announce until the end it
// holds the allow lock (allowLockFile; another allow under way makes it
// ErrBindingBusy before anything is sent), so a dotfiles job the parent
// relays once it took the announce waits for the write. It prints nothing.
func AllowLocalCap(ctx context.Context, dir string, b *Binding, c string) (LocalAllowance, error) {
	if !IsLocalCap(c) {
		return LocalAllowance{}, errUnknownLocalCap(c)
	}
	if b == nil {
		return LocalAllowance{}, ErrNotBound
	}
	a, err := newLink(b)
	if err != nil {
		return LocalAllowance{}, err
	}
	release, err := lockAgentFile(dir, allowLockFile, bindingLockWait, false)
	if err != nil {
		return LocalAllowance{}, err
	}
	defer release()
	if err := a.AnnounceLocalCap(ctx, c, true); err != nil {
		return LocalAllowance{}, err
	}
	since := time.Now().UTC()
	unlock, err := lockBinding(dir, bindingLockWait, false)
	if errors.Is(err, ErrNotBound) {
		return LocalAllowance{}, ErrBindingChanged
	}
	if err != nil {
		return LocalAllowance{}, err
	}
	defer unlock()
	cur, err := LoadBinding(dir)
	if errors.Is(err, ErrNotBound) {
		return LocalAllowance{}, ErrBindingChanged
	}
	if err != nil {
		return LocalAllowance{}, err
	}
	if !sameCredential(cur.Credential, b.Credential) {
		return LocalAllowance{}, ErrBindingChanged
	}
	al := cur.setAllowance(c, since)
	if err := SaveBinding(dir, cur); err != nil {
		return LocalAllowance{}, err
	}
	return al, nil
}

// DenyResult is what DenyLocalCap did.
type DenyResult struct {
	// Removed is true when parent.json held an allowance for the capability
	// and it was removed.
	Removed bool
	// Notified is nil when the parent took the announcement; else why not
	// (ErrRevoked for a 401, ErrParentTooOld for a 404,
	// ErrTooManyAllowanceChanges for a 429, a network error).
	// The local allowance is gone either way: a parent that missed it drops
	// its mirror at the next job the child refuses.
	Notified error
}

// DenyLocalCap is `envmgr agent deny <cap>`: under the binding lock it reads
// parent.json again and removes the local allowance (narrowing is always
// safe, so no confirmation is needed), releases the lock, and then announces
// allowed:false to the parent best-effort (also when nothing was removed, so
// a stale mirror on the parent is corrected). The error is for the local
// part only (ErrNotBound, ErrBindingBusy, the file); the announce's outcome
// is DenyResult.Notified. It prints nothing.
func DenyLocalCap(ctx context.Context, dir, c string) (DenyResult, error) {
	var res DenyResult
	if !IsLocalCap(c) {
		return res, errUnknownLocalCap(c)
	}
	b, err := func() (*Binding, error) {
		unlock, err := lockBinding(dir, bindingLockWait, false)
		if err != nil {
			return nil, err
		}
		defer unlock()
		b, err := LoadBinding(dir)
		if err != nil {
			return nil, err
		}
		if res.Removed = b.dropAllowance(c, nil); res.Removed {
			if err := SaveBinding(dir, b); err != nil {
				res.Removed = false
				return nil, err
			}
		}
		return b, nil
	}()
	if err != nil {
		return res, err
	}
	a, err := newLink(b)
	if err != nil {
		res.Notified = err
		return res, nil
	}
	res.Notified = a.AnnounceLocalCap(ctx, c, false)
	return res, nil
}

// newLink is an Agent for b that only talks to the parent (announce, leave):
// no store, no privilege detection.
func newLink(b *Binding) (*Agent, error) {
	c, err := pinnedClient(b.Fingerprint, 60*time.Second)
	if err != nil {
		return nil, err
	}
	return &Agent{b: b, http: c, log: discardLogger()}, nil
}

// allowedNow reports whether parent.json in dir, read again now, holds
// credential (the running agent's) and an allowance for c. No lock is
// needed: the file is replaced atomically. A missing file, another
// credential or no entry is false; a file that cannot be read is an error
// (the caller refuses then too).
func allowedNow(dir, credential, c string) (bool, error) {
	ok, _, err := allowanceOf(dir, credential, c)
	return ok, err
}

// allowanceOf is allowedNow that also says whether the file holds
// credential (mine).
func allowanceOf(dir, credential, c string) (ok, mine bool, err error) {
	if dir == "" || credential == "" {
		return false, false, nil
	}
	b, err := LoadBinding(dir)
	if errors.Is(err, ErrNotBound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	mine = sameCredential(b.Credential, credential)
	return mine && b.Allows(c), mine, nil
}

// allowanceSettled is allowedNow for the running agent (its dotfiles jobs
// and the inventory's dotfiles detail). When parent.json holds credential
// but no allowance of c while an allow of this machine holds the allow lock
// (AllowLocalCap, between the parent's 204 and its write), it waits for that
// allow, up to allowSettleWait, and reads the file again: what the allow
// wrote counts, and an allow that wrote nothing leaves it false. An allow
// still under way after the wait is errAllowUnderway (the job is answered
// locked, so the parent keeps its mirror). Without an allow under way this
// costs one look at the lock file; it never creates it.
func allowanceSettled(dir, credential, c string) (bool, error) {
	ok, mine, err := allowanceOf(dir, credential, c)
	if ok || !mine || err != nil {
		return ok, err
	}
	lock := filepath.Join(dir, allowLockFile)
	if _, err := os.Lstat(lock); err != nil {
		return false, nil // no allow ever ran on this machine
	}
	unlock, err := filelock.TryLockFor(lock, allowSettleWait)
	switch {
	case errors.Is(err, filelock.ErrBusy):
		return false, errAllowUnderway
	case err != nil:
		return false, nil // a lock an allow cannot take either: none is under way
	}
	unlock()
	ok, _, err = allowanceOf(dir, credential, c)
	return ok, err
}

// sinceSkew is how far past this machine's clock an allowance's Since may
// lie and still count as recorded after a ping began. An allow records the
// time after the parent's 204, before the reconcile reads the file, so a
// Since further ahead was not written by an allow that raced the ping (the
// clock was set back since, or the file was edited by hand); the reconcile
// treats it as recorded before the ping.
const sinceSkew = 5 * time.Minute

// reconcileAllowances narrows the local allowances to what the parent still
// lists. start is when the ping that returned info began. For every local
// capability (LocalCaps) the parent's caps lack, it drops the allowances
// recorded before start (or more than sinceSkew ahead of now), under the
// binding lock, from parent.json read again, and only when the file still
// holds the running credential: an allow that got its 204 after the ping
// began keeps its fresh allowance, and a join --force or a leave in between
// is never undone. It never adds an allowance, never tells the parent
// anything and never writes the in-memory binding. A busy lock skips this
// round. When it dropped the packages allowance, it then cancels the open
// package requests that are not running (grant_removed; a running one is
// left to the person who approved it), after the binding lock is released:
// the binding lock and the request-store lock are never held together.
func (a *Agent) reconcileAllowances(start time.Time, info AgentInfo) {
	dropped := a.narrowAllowances(start, info)
	if slices.Contains(dropped, CapPackages) {
		a.packagesCancelOpen(pkgrequest.ReasonGrantRemoved)
	}
}

// narrowAllowances is the binding part of reconcileAllowances, under the
// binding lock; it returns the capabilities whose allowance it removed.
func (a *Agent) narrowAllowances(start time.Time, info AgentInfo) []string {
	if a.BindingDir == "" {
		return nil
	}
	var lacking []string
	for _, c := range LocalCaps {
		if !HasCap(info.Caps, c) {
			lacking = append(lacking, c)
		}
	}
	if len(lacking) == 0 {
		return nil
	}
	// cheap look first: most rounds find nothing to narrow and take no lock
	if cur, err := LoadBinding(a.BindingDir); err != nil || !sameCredential(cur.Credential, a.b.Credential) || !holdsAny(cur, lacking) {
		return nil
	}
	a.reconcileStage("checked")
	unlock, err := lockBinding(a.BindingDir, bindingLockWait, false)
	if err != nil {
		if errors.Is(err, ErrBindingBusy) {
			a.log.Printf("local allowances not checked this round: %v", err)
		}
		return nil
	}
	defer unlock()
	a.reconcileStage("locked")
	cur, err := LoadBinding(a.BindingDir)
	if err != nil || !sameCredential(cur.Credential, a.b.Credential) {
		return nil
	}
	ahead := time.Now().Add(sinceSkew)
	stale := func(al LocalAllowance) bool { return al.Since.Before(start) || al.Since.After(ahead) }
	var dropped []string
	for _, c := range lacking {
		if cur.dropAllowance(c, stale) {
			dropped = append(dropped, c)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	if err := SaveBinding(a.BindingDir, cur); err != nil {
		a.log.Printf("could not narrow the local allowances: %v", err)
		return nil
	}
	a.log.Printf("the parent no longer lists %v; removed the local allowance (allow it again with `envmgr agent allow`)", dropped)
	return dropped
}

func holdsAny(b *Binding, caps []string) bool {
	for _, c := range caps {
		if b.Allows(c) {
			return true
		}
	}
	return false
}

// reconcileStage calls the test hook between the steps of a reconcile.
func (a *Agent) reconcileStage(stage string) {
	if a.reconcileHook != nil {
		a.reconcileHook(stage)
	}
}

// reconcileNow pings the parent and narrows the local allowances to its
// answer (the reconcile timer of Run).
func (a *Agent) reconcileNow(ctx context.Context) {
	if a.BindingDir == "" {
		return
	}
	start := time.Now()
	info, err := a.Ping(ctx)
	if err != nil {
		return // the poll loop handles a revocation or a lost parent
	}
	a.reconcileAllowances(start, info)
}
