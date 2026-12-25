package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The hub side of package requests (admin panel phase F, sections 3, 4, 6, 8
// and 11 of .claude/plans/admin-panel-phase-F.md): the mirror of every
// machine's requests (package-requests.json, hubstate.go), the methods the
// web layer builds its routes on, the checks of the machines' answers, the
// report route and the packages.* events.
//
// The child is the authority on a request's state. The hub adds only its own
// states (held: a draft an API token made; requested: a request in relay),
// the overdue display, and the hub-final closings of records that never
// reached, or are not on, the machine: a held draft that expired (24 hours)
// or was cancelled (by_parent, grant_removed, token_revoked), and a request
// the machine answered unknown_request to (not_at_machine). Everything else
// moves only on the machine's checked answers and reports.
//
// Nothing here sends a command, a manager, a package file, a catalog, a
// path or a URL: a request carries group or catalog names only, and
// nothing is installed unless a person at the machine approves it there.

// TokenAlive reports whether the API token with the given store id still
// exists and is neither revoked nor expired. The hub applies it to held
// drafts whenever it reads a machine's records: a draft of a token that is
// gone becomes hub-final cancelled (token_revoked). nil skips that check.
type TokenAlive func(tokenID string) bool

// packagesError is a hub refusal of a package request operation with its
// pkgrequest code; its text is the code's fixed text.
type packagesError struct {
	code string
	text string
}

func (e *packagesError) Error() string { return e.text }

func newPackagesError(code string) error {
	return &packagesError{code: code, text: pkgrequest.ErrorText(code)}
}

// The hub's own refusals of package request operations. Each carries its
// pkgrequest code (PackagesErrorCode) and that code's fixed text; the web
// layer maps them to their status (section 6): request_open, drafts_full,
// not_held, running and request_final 409, rate_limited 429, invalid_answer
// 502.
var (
	// ErrPackagesRequestOpen: the machine has an open request on the hub
	// (requested, unconfirmed included, planning, awaiting_approval or
	// running, and not overdue). Held drafts never count.
	ErrPackagesRequestOpen = newPackagesError(pkgrequest.CodeRequestOpen)
	// ErrPackagesRateLimited: pkgrequest.MaxPerDay requests were sent to the
	// machine in the last pkgrequest.RateWindow, or (for a draft) the token
	// created pkgrequest.MaxDraftsPerToken drafts in it.
	ErrPackagesRateLimited = newPackagesError(pkgrequest.CodeRateLimited)
	// ErrPackagesDraftsFull: the machine has pkgrequest.MaxHeldDrafts held
	// drafts.
	ErrPackagesDraftsFull = newPackagesError(pkgrequest.CodeDraftsFull)
	// ErrPackagesNotHeld: a send of a request that is not a held draft.
	ErrPackagesNotHeld = newPackagesError(pkgrequest.CodeNotHeld)
	// ErrPackagesRequestFinal: the request has ended (a send of a draft that
	// expired or whose token is gone, a cancel of a final request).
	ErrPackagesRequestFinal = newPackagesError(pkgrequest.CodeRequestFinal)
	// ErrPackagesRunning: a cancel of a request being installed; only the
	// person at the machine can stop it.
	ErrPackagesRunning = newPackagesError(pkgrequest.CodeRunning)
	// ErrPackagesInvalidAnswer: the machine's answer to a packages job failed
	// the hub's check (checkHubPackagesAnswer); nothing of it was used. The web
	// layer answers 502 invalid_answer.
	ErrPackagesInvalidAnswer error = &packagesError{code: CodeInvalidAnswer, text: "the machine sent an invalid answer"}
	// ErrPackagesRequestNotFound: no such request of that machine in the
	// hub's mirror (404).
	ErrPackagesRequestNotFound = errors.New("package request not found")
)

// errInvalidPackagesAnswer is wrapped by every refusal of
// checkHubPackagesAnswer; the texts name fields and positions only.
var errInvalidPackagesAnswer = errors.New("invalid packages answer")

func invalidPackagesAnswer(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errInvalidPackagesAnswer, fmt.Sprintf(format, args...))
}

// errPackagesRequestRelay refuses packages.request through Relay: the hub
// sends a request only with its mirror record (SendPackagesRequest,
// SendPackagesDraft).
var errPackagesRequestRelay = errors.New("packages.request is sent only through the hub's package request methods")

// PackagesErrorCode returns the pkgrequest code of one of the hub's package
// request refusals (ErrPackagesRequestOpen and the others above,
// ErrPackagesInvalidAnswer's invalid_answer), or "" for any other error.
func PackagesErrorCode(err error) string {
	var pe *packagesError
	if errors.As(err, &pe) {
		return pe.code
	}
	return ""
}

// PackagesRequest is one request of the hub's mirror as the API shows it
// (section 6, "Request object"). Times are the hub's own; message is the
// fixed text of the state and reason. It never carries the drafting token's
// store id, a command line, a path or any child text.
type PackagesRequest struct {
	ID          string                `json:"id"`
	Machine     string                `json:"machine"`
	State       string                `json:"state"`
	Reason      string                `json:"reason"`
	Spec        pkgrequest.Spec       `json:"spec"`
	RequestedBy string                `json:"requestedBy"`
	DraftedBy   string                `json:"draftedBy,omitempty"`
	CreatedAt   time.Time             `json:"createdAt"`
	UpdatedAt   time.Time             `json:"updatedAt"`
	LastHeardAt time.Time             `json:"lastHeardAt,omitzero"`
	Overdue     bool                  `json:"overdue"`
	Unconfirmed bool                  `json:"unconfirmed"`
	Approved    bool                  `json:"approved"`
	Plan        *pkgrequest.Plan      `json:"plan,omitempty"`
	Result      *pkgrequest.RunResult `json:"result,omitempty"`
	Message     string                `json:"message"`
}

// ---------------------------------------------------------------------------
// Mirror rules

// hubOpenState reports whether a record in state counts as open on the hub
// before the overdue rule: requested (unconfirmed included), planning,
// awaiting_approval or running. Held drafts are not open (decision 35).
func hubOpenState(state string) bool {
	return state == pkgrequest.StateRequested || pkgrequest.IsOpen(state)
}

// overdue reports whether r is open and nothing was heard from the machine
// about it for pkgrequest.OverdueAfter: it is shown overdue and no longer
// counts as open on the hub.
func (r *pkgRecord) overdue(now time.Time) bool {
	return hubOpenState(r.State) && now.Sub(r.LastHeardAt) > pkgrequest.OverdueAfter
}

// openOnHub reports whether r takes the machine's one open slot.
func (r *pkgRecord) openOnHub(now time.Time) bool {
	return hubOpenState(r.State) && !r.overdue(now)
}

// setState moves r to state with reason at now, recording when the hub first
// saw the state.
func (r *pkgRecord) setState(state, reason string, now time.Time) {
	r.State, r.Reason, r.UpdatedAt = state, reason, now
	if r.StateTimes == nil {
		r.StateTimes = map[string]time.Time{}
	}
	if _, ok := r.StateTimes[state]; !ok {
		r.StateTimes[state] = now
	}
}

func (r *pkgRecord) view(machine string, now time.Time) PackagesRequest {
	return PackagesRequest{
		ID: r.ID, Machine: machine, State: r.State, Reason: r.Reason, Spec: r.Spec,
		RequestedBy: r.RequestedBy, DraftedBy: r.DraftedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LastHeardAt: r.LastHeardAt,
		Overdue: r.overdue(now), Unconfirmed: r.Unconfirmed, Approved: r.Approved,
		Plan: r.Plan, Result: r.Result,
		Message: pkgrequest.Message(r.State, r.Reason),
	}
}

// machine returns name's part of m, made on first use.
func (m *pkgMirror) machine(name string) *pkgMachine {
	pm := m.Machines[name]
	if pm == nil {
		pm = &pkgMachine{}
		m.Machines[name] = pm
	}
	return pm
}

// find returns the record id of enrollment in pm, or nil. A record made for
// another enrollment of the name is never found.
func (pm *pkgMachine) find(id, enrollment string) *pkgRecord {
	if pm == nil {
		return nil
	}
	for _, r := range pm.Records {
		if r.ID == id && r.Enrollment == enrollment {
			return r
		}
	}
	return nil
}

// remove drops the record id from pm; with refund, also its send (the
// request never reached the machine).
func (pm *pkgMachine) remove(id string, refund bool) {
	pm.Records = slices.DeleteFunc(pm.Records, func(r *pkgRecord) bool { return r.ID == id })
	if refund {
		pm.Sends = slices.DeleteFunc(pm.Sends, func(s pkgSend) bool { return s.Request == id })
	}
}

// notTaken settles r, a request of rec's machine that the machine did not
// take: a session's request is dropped, but a draft an API token made goes
// back to held, so its send can be tried again and the token still finds it
// (its 24 hours run on from CreatedAt). A draft whose machine lost the
// packages grant meanwhile becomes cancelled (grant_removed), as the grant's
// removal does with the held ones. refund takes the send back too (nothing
// reached the machine).
func (pm *pkgMachine) notTaken(rec AgentRecord, r *pkgRecord, refund bool, now time.Time) {
	if r.DraftToken == "" {
		pm.remove(r.ID, refund)
		return
	}
	if refund {
		pm.Sends = slices.DeleteFunc(pm.Sends, func(s pkgSend) bool { return s.Request == r.ID })
	}
	r.SentAt, r.LastHeardAt, r.Unconfirmed = time.Time{}, time.Time{}, false
	delete(r.StateTimes, pkgrequest.StateRequested)
	if !HasCap(rec.Caps, CapPackages) {
		r.setState(pkgrequest.StateCancelled, pkgrequest.ReasonGrantRemoved, now)
		return
	}
	r.setState(pkgrequest.StateHeld, "", now)
}

// sweep applies the hub's lazy rules to name's records at now, and reports
// whether it changed anything: a held draft whose drafting token is gone
// (alive) becomes cancelled (token_revoked), one held for pkgrequest.Expiry
// expired; records of another enrollment, sends older than RateWindow and
// the oldest final records beyond MaxFinalRecords go; and so do the token
// draft times older than RateWindow.
func (m *pkgMirror) sweep(name, enrollment string, now time.Time, alive TokenAlive) bool {
	changed := false
	for id, at := range m.Drafts {
		kept := slices.DeleteFunc(slices.Clone(at), func(t time.Time) bool { return now.Sub(t) >= pkgrequest.RateWindow })
		if len(kept) != len(at) {
			m.Drafts[id] = kept
			changed = true
		}
	}
	pm := m.Machines[name]
	if pm == nil {
		return changed
	}
	n := len(pm.Records)
	pm.Records = slices.DeleteFunc(pm.Records, func(r *pkgRecord) bool { return r == nil || r.Enrollment != enrollment })
	changed = changed || len(pm.Records) != n
	for _, r := range pm.Records {
		if r.State != pkgrequest.StateHeld {
			continue
		}
		switch {
		case alive != nil && !alive(r.DraftToken):
			r.setState(pkgrequest.StateCancelled, pkgrequest.ReasonTokenRevoked, now)
			changed = true
		case now.Sub(r.CreatedAt) >= pkgrequest.Expiry:
			r.setState(pkgrequest.StateExpired, "", now)
			changed = true
		}
	}
	ns := len(pm.Sends)
	pm.Sends = slices.DeleteFunc(pm.Sends, func(s pkgSend) bool { return now.Sub(s.At) >= pkgrequest.RateWindow })
	changed = changed || len(pm.Sends) != ns
	var finals []*pkgRecord
	for _, r := range pm.Records {
		if pkgrequest.IsFinal(r.State) {
			finals = append(finals, r)
		}
	}
	if len(finals) > pkgrequest.MaxFinalRecords {
		sort.SliceStable(finals, func(i, j int) bool { return finals[i].UpdatedAt.After(finals[j].UpdatedAt) })
		drop := map[*pkgRecord]bool{}
		for _, r := range finals[pkgrequest.MaxFinalRecords:] {
			drop[r] = true
		}
		pm.Records = slices.DeleteFunc(pm.Records, func(r *pkgRecord) bool { return drop[r] })
		changed = true
	}
	return changed
}

// sendRefusal is the hub's refusal to send a request to pm now: another
// open request (exclude is the record being sent, never counted), or the
// machine's daily rate.
func (pm *pkgMachine) sendRefusal(exclude string, now time.Time) error {
	if pm == nil {
		return nil
	}
	for _, r := range pm.Records {
		if r.ID != exclude && r.openOnHub(now) {
			return ErrPackagesRequestOpen
		}
	}
	sent := 0
	for _, s := range pm.Sends {
		if now.Sub(s.At) < pkgrequest.RateWindow {
			sent++
		}
	}
	if sent >= pkgrequest.MaxPerDay {
		return ErrPackagesRateLimited
	}
	return nil
}

// draftRefusal is the hub's refusal of a new held draft for pm by the token
// tokenID: the machine's held drafts, then the token's daily drafts.
func (m *pkgMirror) draftRefusal(pm *pkgMachine, tokenID string, now time.Time) error {
	held := 0
	if pm != nil {
		for _, r := range pm.Records {
			if r.State == pkgrequest.StateHeld {
				held++
			}
		}
	}
	if held >= pkgrequest.MaxHeldDrafts {
		return ErrPackagesDraftsFull
	}
	made := 0
	for _, t := range m.Drafts[tokenID] {
		if now.Sub(t) < pkgrequest.RateWindow {
			made++
		}
	}
	if made >= pkgrequest.MaxDraftsPerToken {
		return ErrPackagesRateLimited
	}
	return nil
}

// agentNamed returns the agent record of name in agents.
func agentNamed(agents []AgentRecord, name string) (AgentRecord, error) {
	for _, a := range agents {
		if a.Name == name {
			return a, nil
		}
	}
	return AgentRecord{}, fmt.Errorf("%w: %q", ErrAgentNotFound, name)
}

// packagesTarget is the hub's check of a machine a request is made for, in
// the order of section 6: known (ErrAgentNotFound), the mirror of its
// packages allowance (ErrAgentNoPackages), the read-write role
// (ErrAgentReadOnly).
func packagesTarget(agents []AgentRecord, name string) (AgentRecord, error) {
	rec, err := agentNamed(agents, name)
	switch {
	case err != nil:
		return AgentRecord{}, err
	case !HasCap(rec.Caps, CapPackages):
		return AgentRecord{}, ErrAgentNoPackages
	case rec.Role != RoleReadWrite:
		return AgentRecord{}, ErrAgentReadOnly
	}
	return rec, nil
}

// pkgEvent is one packages.* event, emitted after the mirror was written.
type pkgEvent struct {
	name   string
	fields map[string]string
}

// updatePackages runs fn on agents.json and the mirror under the state lock.
// When fn says so (write, even with an error: a sweep is kept), the mirror is
// written; then, only after a write that succeeded, its events are emitted
// under h.mu, in the order the state lock gave the changes. fn's error is
// returned as is.
func (h *Hub) updatePackages(fn func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error)) error {
	return h.state.withLock(func() error {
		agents, err := h.state.readAgents()
		if err != nil {
			return err
		}
		m, err := h.state.readPackagesMirror()
		if err != nil {
			return err
		}
		write, evs, ferr := fn(agents, m)
		if write {
			if err := h.state.writePackagesMirror(m); err != nil {
				return err
			}
		}
		if ferr != nil {
			return ferr
		}
		if len(evs) > 0 {
			h.mu.Lock()
			for _, ev := range evs {
				h.emit(ev.name, ev.fields)
			}
			h.mu.Unlock()
		}
		return nil
	})
}

// readPackages reads agents.json and the mirror without the state lock, for
// a read or a check of name: it returns the machine's record and its sweep
// at now. A sweep that changed anything is written under the state lock
// (read again there), so a lazy closing is kept.
func (h *Hub) readPackages(name string, alive TokenAlive) (AgentRecord, *pkgMirror, time.Time, error) {
	now := h.now().UTC()
	agents, err := h.state.readAgents()
	if err != nil {
		return AgentRecord{}, nil, now, err
	}
	rec, err := agentNamed(agents, name)
	if err != nil {
		return AgentRecord{}, nil, now, err
	}
	m, err := h.state.readPackagesMirror()
	if err != nil {
		return AgentRecord{}, nil, now, err
	}
	if !m.sweep(name, enrollmentOf(rec), now, alive) {
		return rec, m, now, nil
	}
	err = h.updatePackages(func(agents []AgentRecord, locked *pkgMirror) (bool, []pkgEvent, error) {
		cur, err := agentNamed(agents, name)
		if err != nil {
			return false, nil, err
		}
		rec, m = cur, locked
		return m.sweep(name, enrollmentOf(cur), now, alive), nil, nil
	})
	return rec, m, now, err
}

// ---------------------------------------------------------------------------
// The methods the web layer builds on (section 6)

// CheckPackagesSend is the hub's check before a session's create is sent
// (and before its TOTP re-check), in the order of section 6: the machine is
// known (ErrAgentNotFound), its packages mirror is there (ErrAgentNoPackages),
// the binding is read-write (ErrAgentReadOnly), it has no open request
// (ErrPackagesRequestOpen; held drafts and overdue records do not count) and
// is under its daily rate (ErrPackagesRateLimited). It writes nothing but
// the lazy closings of held drafts (alive). SendPackagesRequest checks all
// of it again under the state lock.
func (h *Hub) CheckPackagesSend(machine string, alive TokenAlive) error {
	rec, m, now, err := h.readPackages(machine, alive)
	if err != nil {
		return err
	}
	if _, err := packagesTarget([]AgentRecord{rec}, machine); err != nil {
		return err
	}
	return m.Machines[machine].sendRefusal("", now)
}

// SendPackagesRequest sends a session's request for spec to machine
// (requestedBy "admin"): under the state lock it checks what
// CheckPackagesSend checks, creates the requested record and counts the send
// in the machine's rate; then it relays packages.request with the two-phase
// timer and settles the record by the outcome:
//
//   - the machine's checked answer (Result, nil error): a request it took
//     moves to planning; a refusal (Result.Code, the fixed text in
//     Result.Error) deletes the record (the machine stored nothing);
//   - ErrPackagesInvalidAnswer: the record stays requested, unconfirmed;
//   - ErrRelayTimeout after delivery (or the caller leaving after it): the
//     record stays requested, unconfirmed, until the machine reports;
//   - anything else before delivery (ErrNotDelivered, ErrAgentOffline,
//     ErrAgentBusy or ErrDotfilesBusy, a grant removed meanwhile, the caller
//     leaving): the record is deleted and the send taken back; the machine
//     never received the job.
//
// The PackagesRequest is the record after that (zero when it was deleted).
// spec must be valid (pkgrequest.Spec.Validate); an invalid one is returned
// as that error, and nothing is stored.
func (h *Hub) SendPackagesRequest(ctx context.Context, machine string, spec pkgrequest.Spec, alive TokenAlive) (PackagesRequest, Result, error) {
	if err := spec.Validate(); err != nil {
		return PackagesRequest{}, Result{}, err
	}
	id := randomID(16)
	now := h.now().UTC()
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, err := packagesTarget(agents, machine)
		if err != nil {
			return false, nil, err
		}
		enr := enrollmentOf(rec)
		swept := m.sweep(machine, enr, now, alive)
		pm := m.machine(machine)
		if err := pm.sendRefusal("", now); err != nil {
			return swept, nil, err
		}
		r := &pkgRecord{
			ID: id, Enrollment: enr, Spec: spec, RequestedBy: pkgrequest.RequestedByAdmin,
			CreatedAt: now, SentAt: now, LastHeardAt: now,
		}
		r.setState(pkgrequest.StateRequested, "", now)
		pm.Records = append(pm.Records, r)
		pm.Sends = append(pm.Sends, pkgSend{Request: id, At: now})
		return true, nil, nil
	})
	if err != nil {
		return PackagesRequest{}, Result{}, err
	}
	return h.relayPackagesRequest(ctx, machine, id, spec, pkgrequest.RequestedByAdmin)
}

// CheckPackagesDraft is the hub's check before an API token's create stores
// a held draft for machine: the machine is known, its packages mirror is
// there and the binding is read-write (as CheckPackagesSend), it has fewer
// than pkgrequest.MaxHeldDrafts held drafts (ErrPackagesDraftsFull) and the
// token (tokenID, its store id) made fewer than MaxDraftsPerToken drafts in
// the last RateWindow (ErrPackagesRateLimited). Drafts never count toward the
// machine's open slot or its rate.
func (h *Hub) CheckPackagesDraft(machine, tokenID string, alive TokenAlive) error {
	rec, m, now, err := h.readPackages(machine, alive)
	if err != nil {
		return err
	}
	if _, err := packagesTarget([]AgentRecord{rec}, machine); err != nil {
		return err
	}
	return m.draftRefusal(m.Machines[machine], tokenID, now)
}

// CreatePackagesDraft stores a held draft of spec for machine, drafted by the
// API token named tokenName with store id tokenID, after the checks of
// CheckPackagesDraft under the state lock. Nothing reaches the machine: only
// a session's SendPackagesDraft sends it. requestedBy and draftedBy are
// "token:<tokenName>"; the store id is kept for the token check (alive) and
// never shown.
func (h *Hub) CreatePackagesDraft(machine string, spec pkgrequest.Spec, tokenName, tokenID string, alive TokenAlive) (PackagesRequest, error) {
	if err := spec.Validate(); err != nil {
		return PackagesRequest{}, err
	}
	by := pkgrequest.RequestedByToken(tokenName)
	if !pkgrequest.ValidRequestedBy(by) || tokenID == "" {
		return PackagesRequest{}, errors.New("a draft needs the drafting token's name and id")
	}
	now := h.now().UTC()
	var view PackagesRequest
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, err := packagesTarget(agents, machine)
		if err != nil {
			return false, nil, err
		}
		enr := enrollmentOf(rec)
		swept := m.sweep(machine, enr, now, alive)
		pm := m.machine(machine)
		if err := m.draftRefusal(pm, tokenID, now); err != nil {
			return swept, nil, err
		}
		r := &pkgRecord{
			ID: randomID(16), Enrollment: enr, Spec: spec, RequestedBy: by,
			DraftedBy: by, DraftToken: tokenID, CreatedAt: now,
		}
		r.setState(pkgrequest.StateHeld, "", now)
		pm.Records = append(pm.Records, r)
		m.Drafts[tokenID] = append(m.Drafts[tokenID], now)
		view = r.view(machine, now)
		return true, nil, nil
	})
	if err != nil {
		return PackagesRequest{}, err
	}
	return view, nil
}

// draftSendRefusal checks the send of draft id of rec's machine, in the
// order of section 6: the record (ErrPackagesRequestNotFound), ended
// (ErrPackagesRequestFinal: a draft that expired, was cancelled or whose
// token is gone), held (ErrPackagesNotHeld), then the mirror, the role, the
// open slot (the draft itself never counts) and the rate.
func draftSendRefusal(rec AgentRecord, m *pkgMirror, id string, now time.Time) (*pkgRecord, error) {
	pm := m.Machines[rec.Name]
	r := pm.find(id, enrollmentOf(rec))
	switch {
	case r == nil:
		return nil, ErrPackagesRequestNotFound
	case pkgrequest.IsFinal(r.State):
		return nil, ErrPackagesRequestFinal
	case r.State != pkgrequest.StateHeld:
		return nil, ErrPackagesNotHeld
	}
	if _, err := packagesTarget([]AgentRecord{rec}, rec.Name); err != nil {
		return nil, err
	}
	if err := pm.sendRefusal(id, now); err != nil {
		return nil, err
	}
	return r, nil
}

// CheckPackagesDraftSend is the hub's check before a session sends the held
// draft id of machine (and before its TOTP re-check): the machine is known
// (ErrAgentNotFound), then draftSendRefusal. A draft whose token is gone
// (alive) is made cancelled (token_revoked) first, so it answers
// ErrPackagesRequestFinal.
func (h *Hub) CheckPackagesDraftSend(machine, id string, alive TokenAlive) error {
	rec, m, now, err := h.readPackages(machine, alive)
	if err != nil {
		return err
	}
	_, err = draftSendRefusal(rec, m, id, now)
	return err
}

// SendPackagesDraft sends the held draft id of machine: under the state lock
// the checks of CheckPackagesDraftSend, then the draft becomes requested and
// counts once in the machine's rate, now; then the relay with requestedBy
// the drafting token ("token:<name>") and the outcomes of
// SendPackagesRequest, except that a draft the machine did not take (a
// refusal, or nothing reached it) is held again instead of deleted
// (notTaken). Its overdue clock starts at the send.
func (h *Hub) SendPackagesDraft(ctx context.Context, machine, id string, alive TokenAlive) (PackagesRequest, Result, error) {
	now := h.now().UTC()
	var spec pkgrequest.Spec
	var by string
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, err := agentNamed(agents, machine)
		if err != nil {
			return false, nil, err
		}
		swept := m.sweep(machine, enrollmentOf(rec), now, alive)
		r, err := draftSendRefusal(rec, m, id, now)
		if err != nil {
			return swept, nil, err
		}
		r.SentAt, r.LastHeardAt = now, now
		r.setState(pkgrequest.StateRequested, "", now)
		pm := m.machine(machine)
		pm.Sends = append(pm.Sends, pkgSend{Request: id, At: now})
		spec, by = r.Spec, r.RequestedBy
		return true, nil, nil
	})
	if err != nil {
		return PackagesRequest{}, Result{}, err
	}
	return h.relayPackagesRequest(ctx, machine, id, spec, by)
}

// relayPackagesRequest relays packages.request id to machine and settles its
// mirror record by the outcome (SendPackagesRequest). The machine's answer
// itself is applied by result (applyPackagesAnswer), whether or not the
// caller still waits.
func (h *Hub) relayPackagesRequest(ctx context.Context, machine, id string, spec pkgrequest.Spec, by string) (PackagesRequest, Result, error) {
	job := Job{Op: OpPackagesRequest, Args: JobArgs{RequestID: id, PackageGroups: spec.Groups, PackageNames: spec.Names, RequestedBy: by}}
	res, pj, err := h.relayJob(ctx, machine, job)
	switch {
	case err == nil, errors.Is(err, ErrPackagesInvalidAnswer):
		// settled by result
	case errors.Is(err, ErrRelayTimeout),
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && h.packagesDelivered(pj):
		// The machine may have stored it: it reports, or the record turns
		// overdue.
		h.settlePackagesRequest(machine, id, false)
	default:
		// Nothing reached the machine.
		h.settlePackagesRequest(machine, id, true)
	}
	view, verr := h.PackagesRequest(machine, id, nil)
	if verr != nil {
		view = PackagesRequest{}
	}
	return view, res, err
}

// settlePackagesRequest settles a record still requested after its relay
// ended without an answer: when nothing reached the machine (remove), its
// send is taken back and it is deleted, or a draft held again (notTaken);
// else it is marked unconfirmed. A record the
// machine moved meanwhile (an answer or a report) is left alone.
func (h *Hub) settlePackagesRequest(machine, id string, remove bool) {
	now := h.now().UTC()
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, err := agentNamed(agents, machine)
		if err != nil {
			return false, nil, nil // revoked: its records went with it
		}
		pm := m.Machines[machine]
		r := pm.find(id, enrollmentOf(rec))
		if r == nil || r.State != pkgrequest.StateRequested {
			return false, nil, nil
		}
		if remove {
			pm.notTaken(rec, r, true, now)
			return true, nil, nil
		}
		if r.Unconfirmed {
			return false, nil, nil
		}
		r.Unconfirmed, r.UpdatedAt = true, now
		return true, nil, nil
	})
	if err != nil {
		h.log.Printf("agent=%s packages request=%s: the mirror could not be updated after the relay", machine, shortRequestID(id))
	}
}

// CancelPackagesRequest cancels request id of machine (section 6, "Cancel";
// no grant needed, any role): a held draft becomes hub-final cancelled
// (by_parent) at once, with nothing relayed; requested (unconfirmed
// included), planning and awaiting_approval relay packages.cancel, and the
// Result is the machine's checked answer: its state, or a refusal code
// (running, request_final); unknown_request makes the record hub-final
// cancelled (not_at_machine) and frees the machine at once (the returned
// PackagesRequest shows it). A running request is ErrPackagesRunning and a
// final one ErrPackagesRequestFinal, with nothing relayed; an unknown one
// ErrPackagesRequestNotFound. Relay errors (ErrAgentOffline and the rest)
// are returned as Relay returns them. The machine's cancelled state reaches
// the mirror with its report.
func (h *Hub) CancelPackagesRequest(ctx context.Context, machine, id string, alive TokenAlive) (PackagesRequest, Result, error) {
	now := h.now().UTC()
	var view PackagesRequest
	relay := false
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, err := agentNamed(agents, machine)
		if err != nil {
			return false, nil, err
		}
		swept := m.sweep(machine, enrollmentOf(rec), now, alive)
		r := m.Machines[machine].find(id, enrollmentOf(rec))
		switch {
		case r == nil:
			return swept, nil, ErrPackagesRequestNotFound
		case r.State == pkgrequest.StateHeld:
			r.setState(pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now)
			view = r.view(machine, now)
			return true, nil, nil
		case r.State == pkgrequest.StateRunning:
			return swept, nil, ErrPackagesRunning
		case pkgrequest.IsFinal(r.State):
			return swept, nil, ErrPackagesRequestFinal
		}
		relay = true
		return swept, nil, nil
	})
	if err != nil || !relay {
		return view, Result{}, err
	}
	res, err := h.Relay(ctx, machine, Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: id}})
	if v, verr := h.PackagesRequest(machine, id, alive); verr == nil {
		view = v
	}
	return view, res, err
}

// CancelPackagesDrafts makes every held draft of machine hub-final cancelled
// (grant_removed), for the panel's removal of the packages grant, and
// returns them (one audit entry each). It first applies the lazy closings
// like every other read (sweep): a draft over 24 h old becomes expired, a
// draft of a token that check reports gone token_revoked, and records of an
// earlier enrollment are dropped; none of those is returned, as the grant
// removal did not close them. A nil check skips the token check, as for
// the other methods. Nothing is relayed; the
// caller cancels an open request on the machine with CancelPackagesRequest.
// An unknown machine is ErrAgentNotFound.
func (h *Hub) CancelPackagesDrafts(machine string, check TokenAlive) ([]PackagesRequest, error) {
	now := h.now().UTC()
	var out []PackagesRequest
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, err := agentNamed(agents, machine)
		if err != nil {
			return false, nil, err
		}
		enrollment := enrollmentOf(rec)
		swept := m.sweep(machine, enrollment, now, check)
		pm := m.Machines[machine]
		if pm == nil {
			return swept, nil, nil
		}
		for _, r := range pm.Records {
			if r.State == pkgrequest.StateHeld && r.Enrollment == enrollment {
				r.setState(pkgrequest.StateCancelled, pkgrequest.ReasonGrantRemoved, now)
				out = append(out, r.view(machine, now))
			}
		}
		return swept || len(out) > 0, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PackagesRequests lists machine's requests in the hub's mirror, at most
// pkgrequest.MaxListed of them, newest first, after the lazy closings of held
// drafts (alive). Which records are listed goes by rank, newest first within
// a rank: first the records that are current (held drafts and the request
// that takes the open slot: requested, unconfirmed included, planning,
// awaiting_approval or running, not overdue), then the overdue open ones,
// then the final ones. The current records are at most one open request and
// pkgrequest.MaxHeldDrafts drafts, so they are always listed, however many
// newer records ended after them (a token's drafts created and cancelled,
// for one): the panel always shows them and their Cancel buttons. Overdue
// records are kept before the final ones, but a child that never reports
// cannot make the list grow past the cap. An unknown machine is
// ErrAgentNotFound.
func (h *Hub) PackagesRequests(machine string, alive TokenAlive) ([]PackagesRequest, error) {
	_, m, now, err := h.readPackages(machine, alive)
	if err != nil {
		return nil, err
	}
	var ranks [3][]PackagesRequest // current, overdue, final
	if pm := m.Machines[machine]; pm != nil {
		for _, r := range pm.Records {
			rank := 2
			switch {
			case r.State == pkgrequest.StateHeld || r.openOnHub(now):
				rank = 0
			case !pkgrequest.IsFinal(r.State):
				rank = 1
			}
			ranks[rank] = append(ranks[rank], r.view(machine, now))
		}
	}
	newest := func(list []PackagesRequest) {
		sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.After(list[j].CreatedAt) })
	}
	out := []PackagesRequest{}
	for _, list := range ranks {
		newest(list)
		out = append(out, list[:min(len(list), pkgrequest.MaxListed-len(out))]...)
	}
	newest(out)
	return out, nil
}

// OpenPackagesRequest returns machine's open request in the hub's mirror,
// read from every record the hub keeps for it, not from the capped list of
// PackagesRequests: the record that takes the machine's open slot
// (requested, unconfirmed included, planning, awaiting_approval or running,
// not overdue) when one does. When none does, it is the newest overdue
// record in one of those states, one that is not running before a running
// one (an overdue running record may still be installing on the machine);
// the view's Overdue tells the two apart. The bool is false when the
// machine has no record in those states. Held drafts are not open. An
// unknown machine is ErrAgentNotFound.
func (h *Hub) OpenPackagesRequest(machine string) (PackagesRequest, bool, error) {
	rec, m, now, err := h.readPackages(machine, nil)
	if err != nil {
		return PackagesRequest{}, false, err
	}
	pm := m.Machines[machine]
	if pm == nil {
		return PackagesRequest{}, false, nil
	}
	enrollment := enrollmentOf(rec)
	var overdue, overdueRunning *pkgRecord
	for _, r := range pm.Records {
		switch {
		case r == nil || r.Enrollment != enrollment || !hubOpenState(r.State):
			continue
		case r.openOnHub(now):
			return r.view(machine, now), true, nil
		case r.State == pkgrequest.StateRunning:
			if overdueRunning == nil || r.CreatedAt.After(overdueRunning.CreatedAt) {
				overdueRunning = r
			}
		default:
			if overdue == nil || r.CreatedAt.After(overdue.CreatedAt) {
				overdue = r
			}
		}
	}
	if overdue == nil {
		overdue = overdueRunning
	}
	if overdue == nil {
		return PackagesRequest{}, false, nil
	}
	return overdue.view(machine, now), true, nil
}

// PackagesRequest returns request id of machine from the hub's mirror, after
// the lazy closings of held drafts (alive): ErrAgentNotFound for an unknown
// machine, ErrPackagesRequestNotFound for an unknown request.
func (h *Hub) PackagesRequest(machine, id string, alive TokenAlive) (PackagesRequest, error) {
	rec, m, now, err := h.readPackages(machine, alive)
	if err != nil {
		return PackagesRequest{}, err
	}
	r := m.Machines[machine].find(id, enrollmentOf(rec))
	if r == nil {
		return PackagesRequest{}, ErrPackagesRequestNotFound
	}
	return r.view(machine, now), nil
}

// ---------------------------------------------------------------------------
// The machines' answers (section 4)

// packagesRefusalCodes lists, per op, the codes a machine may refuse it with
// (section 4, and what the child executor answers): cancel needs no grant
// and has no role or privilege rule; only a request checks names, the open
// slot and the rate; only a cancel finds a request unknown or running.
// planner_busy is a passing refusal of every op: the planning slot or the
// options call is taken, the machine's allowance or request store is busy
// for a moment (an `envmgr agent allow` under way, a store lock held), or
// options took too long. request_final also answers a request whose id the
// machine holds under another binding (no state then).
var packagesRefusalCodes = map[string][]string{
	OpPackagesOptions: {
		CodeNotGranted, CodePrivileged, CodePlanTooLarge, CodePlannerBusy, CodePackagesUnavailable, CodeUnknownOperation,
	},
	OpPackagesRequest: {
		CodeRequestOpen, CodeRateLimited, CodePlannerBusy, CodeRequestFinal,
		CodeUnknownGroup, CodeUnknownPackage, CodeNoPackageFile, CodeFileInvalid, CodeNeedsReview, CodePlanTooLarge,
		CodePackagesUnavailable, CodeNotGranted, CodeUnknownOperation, CodeReadOnly, CodePrivileged,
	},
	OpPackagesCancel: {
		CodeUnknownRequest, CodeRequestFinal, CodeRunning, CodePlannerBusy, CodePackagesUnavailable, CodeUnknownOperation,
	},
}

// checkHubPackagesAnswer (named apart from the child executor's own check of
// what it sends) is the hub's check of a machine's answer to the
// packages job job, before anything reads it. It returns what the hub passes
// on: OK, the code, the fixed text of the code in place of the machine's
// (pkgrequest.ErrorText), and the packages block rebuilt from its checked
// parts; for an answer that fails, the result of CodeInvalidAnswer and an
// error naming fields only (it may be logged). An answer passes when:
//
//   - it carries no block of another op (profile, profiles, hosts,
//     inventory, value, notFound, dotfiles);
//   - OK answers have no code and a packages block: options the options
//     (checkPackagesOptions) and nothing else; request the job's request id
//     and a machine state; cancel the job's request id and cancelled;
//   - a refusal has a code the op may answer (packagesRefusalCodes) and a
//     block only with request_final (the request id, if any, the job's, and
//     a final state; a cancel's request_final needs the block, a request's
//     may come without one) or unknown_package (Name, kept only when it is
//     one of the job's package names); any other block may name only the
//     job's request id, and carries no options.
func checkHubPackagesAnswer(job Job, res Result) (Result, error) {
	out, err := packagesHubAnswer(job, res)
	if err != nil {
		return Result{Code: CodeInvalidAnswer, Error: ErrPackagesInvalidAnswer.Error()}, err
	}
	return out, nil
}

func packagesHubAnswer(job Job, res Result) (Result, error) {
	if res.NotFound || res.Profiles != nil || res.Profile != nil || res.Hosts != nil || res.Inventory != nil || res.Value != "" || res.Dotfiles != nil {
		return Result{}, invalidPackagesAnswer("the answer carries the block of another operation")
	}
	p := res.Packages
	if res.OK {
		if res.Code != "" {
			return Result{}, invalidPackagesAnswer("an OK answer carries a code")
		}
		if p == nil {
			return Result{}, invalidPackagesAnswer("an OK answer has no packages block")
		}
		if job.Op == OpPackagesOptions {
			if p.RequestID != "" || p.State != "" || p.Name != "" || p.Options == nil {
				return Result{}, invalidPackagesAnswer("an options answer carries the options only")
			}
			opts, err := checkPackagesOptions(*p.Options)
			if err != nil {
				return Result{}, err
			}
			return Result{OK: true, Packages: &pkgrequest.Answer{Options: &opts}}, nil
		}
		switch {
		case p.Options != nil || p.Name != "":
			return Result{}, invalidPackagesAnswer("the answer carries a block of options or a name")
		case p.RequestID != job.Args.RequestID:
			return Result{}, invalidPackagesAnswer("the answer names another request")
		case !pkgrequest.IsState(p.State):
			return Result{}, invalidPackagesAnswer("state is not a state of a request on a machine")
		case job.Op == OpPackagesCancel && p.State != pkgrequest.StateCancelled:
			return Result{}, invalidPackagesAnswer("a cancel answers cancelled")
		}
		return Result{OK: true, Packages: &pkgrequest.Answer{RequestID: p.RequestID, State: p.State}}, nil
	}
	if !slices.Contains(packagesRefusalCodes[job.Op], res.Code) {
		return Result{}, invalidPackagesAnswer("the code is not one this operation answers")
	}
	out := Result{Code: res.Code, Error: pkgrequest.ErrorText(res.Code)}
	if p == nil {
		if res.Code == CodeRequestFinal && job.Op == OpPackagesCancel {
			return Result{}, invalidPackagesAnswer("request_final names the request's state")
		}
		return out, nil
	}
	switch {
	case p.Options != nil:
		return Result{}, invalidPackagesAnswer("a refusal carries options")
	case p.RequestID != "" && p.RequestID != job.Args.RequestID:
		return Result{}, invalidPackagesAnswer("the answer names another request")
	}
	switch res.Code {
	case CodeRequestFinal:
		if !pkgrequest.IsFinal(p.State) {
			return Result{}, invalidPackagesAnswer("request_final names a state that is not final")
		}
		out.Packages = &pkgrequest.Answer{RequestID: job.Args.RequestID, State: p.State}
	case CodeUnknownPackage:
		if p.Name != "" && slices.Contains(job.Args.PackageNames, p.Name) {
			out.Packages = &pkgrequest.Answer{Name: p.Name}
		}
	}
	return out, nil
}

// checkPackagesOptions checks an options answer (section 4,
// "packages.options") and returns what the hub keeps: a file block whose
// flags agree (no file: no flag and no group; an invalid file: no group),
// at most pkgrequest.MaxOptionGroups groups with valid, distinct names and
// item counts from 0 to MaxOptionItems (what a valid package file allows
// in one group; the child refuses more with plan_too_large); a catalog of at most MaxCatalogNames
// valid, distinct names. A catalog whose id is not a valid name (as
// catalog.Build requires) or whose revision is below 1 is dropped, its names
// with it, and the answer kept.
func checkPackagesOptions(o pkgrequest.Options) (pkgrequest.Options, error) {
	f := o.File
	switch {
	case !f.Found && (f.Invalid || f.NeedsReview || len(f.Groups) > 0):
		return pkgrequest.Options{}, invalidPackagesAnswer("file: a machine without a package file has no flag or group")
	case f.Invalid && len(f.Groups) > 0:
		return pkgrequest.Options{}, invalidPackagesAnswer("file: an invalid package file lists no group")
	case len(f.Groups) > pkgrequest.MaxOptionGroups:
		return pkgrequest.Options{}, invalidPackagesAnswer("file.groups has more than %d entries", pkgrequest.MaxOptionGroups)
	}
	seen := map[string]bool{}
	for i, g := range f.Groups {
		switch {
		case !pkgid.ValidName(g.Name):
			return pkgrequest.Options{}, invalidPackagesAnswer("file.groups[%d].name is not a valid name", i)
		case seen[g.Name]:
			return pkgrequest.Options{}, invalidPackagesAnswer("file.groups[%d].name repeats an earlier group", i)
		case g.Items < 0 || g.Items > pkgrequest.MaxOptionItems:
			return pkgrequest.Options{}, invalidPackagesAnswer("file.groups[%d].items is out of range", i)
		}
		seen[g.Name] = true
	}
	out := pkgrequest.Options{File: pkgrequest.OptionsFile{Found: f.Found, Invalid: f.Invalid, NeedsReview: f.NeedsReview, Groups: slices.Clone(f.Groups)}}
	c := o.Catalog
	if len(c.Names) > pkgrequest.MaxCatalogNames {
		return pkgrequest.Options{}, invalidPackagesAnswer("catalog.names has more than %d entries", pkgrequest.MaxCatalogNames)
	}
	names := map[string]bool{}
	for i, n := range c.Names {
		switch {
		case !pkgid.ValidName(n):
			return pkgrequest.Options{}, invalidPackagesAnswer("catalog.names[%d] is not a valid name", i)
		case names[n]:
			return pkgrequest.Options{}, invalidPackagesAnswer("catalog.names[%d] repeats an earlier name", i)
		}
		names[n] = true
	}
	if pkgid.ValidName(c.ID) && c.Revision >= 1 {
		out.Catalog = pkgrequest.OptionsCatalog{ID: c.ID, Revision: c.Revision, Names: slices.Clone(c.Names)}
	}
	return out, nil
}

// applyPackagesAnswer moves the mirror by the checked answer res to job,
// claimed for a (invalid: the answer failed its check). Never under h.mu.
//
//   - packages.request: a record still requested (a report that came first
//     wins: an answer never moves a record back) moves to planning when the
//     machine took it and answered planning, or only counts as heard for
//     another state (a repeated delivery); a refusal deletes it, or holds a
//     draft again (notTaken; the machine stored nothing; the send still
//     counts); an invalid answer leaves it
//     requested and unconfirmed.
//   - packages.cancel answered unknown_request: the machine does not have the
//     request, so a requested, planning or awaiting_approval record becomes
//     hub-final cancelled (not_at_machine), freeing the machine at once. No
//     event: nothing ran there.
//
// No answer fires an event; the events come from reports.
func (h *Hub) applyPackagesAnswer(a AgentRecord, job Job, res Result, invalid bool) {
	id := job.Args.RequestID
	if id == "" {
		return
	}
	if job.Op == OpPackagesCancel && (invalid || res.Code != CodeUnknownRequest) {
		return
	}
	now := h.now().UTC()
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		rec, ok := sameEnrollment(agents, a)
		if !ok {
			return false, nil, nil
		}
		pm := m.Machines[a.Name]
		r := pm.find(id, enrollmentOf(a))
		if r == nil {
			return false, nil, nil
		}
		if job.Op == OpPackagesCancel {
			switch r.State {
			case pkgrequest.StateRequested, pkgrequest.StatePlanning, pkgrequest.StateAwaitingApproval:
				r.Unconfirmed = false
				r.setState(pkgrequest.StateCancelled, pkgrequest.ReasonNotAtMachine, now)
				return true, nil, nil
			}
			return false, nil, nil
		}
		if r.State != pkgrequest.StateRequested {
			return false, nil, nil
		}
		switch {
		case invalid:
			r.Unconfirmed, r.UpdatedAt = true, now
		case res.OK:
			r.Unconfirmed, r.LastHeardAt, r.UpdatedAt = false, now, now
			if res.Packages.State == pkgrequest.StatePlanning {
				r.setState(pkgrequest.StatePlanning, "", now)
			}
		case res.Code == CodeRequestFinal:
			// The machine knows this id as ended: it can never take it again.
			pm.remove(id, false)
		default:
			pm.notTaken(rec, r, false, now)
		}
		return true, nil, nil
	})
	if err != nil {
		h.log.Printf("agent=%s op=%s request=%s: the mirror could not be updated with the answer", a.Name, job.Op, shortRequestID(id))
	}
}

// packagesLogSummary sums up a checked packages answer for the hub log: the
// code, the request id's first 8 hex digits, the state, counts. Never a
// group or package name or any child text.
func packagesLogSummary(job Job, res Result) string {
	code := res.Code
	if code == "" {
		code = "-"
	}
	s := fmt.Sprintf("ok=%v code=%s", res.OK, code)
	if id := job.Args.RequestID; id != "" {
		s += " request=" + shortRequestID(id)
	}
	if p := res.Packages; p != nil {
		if p.State != "" {
			s += " state=" + p.State
		}
		if p.Options != nil {
			s += fmt.Sprintf(" groups=%d catalog=%d", len(p.Options.File.Groups), len(p.Options.Catalog.Names))
		}
	}
	return s
}

// shortRequestID is the first 8 hex digits of a request id, for logs.
func shortRequestID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// ---------------------------------------------------------------------------
// The report route (section 8)

// errReportUnknown and errReportRevoked are the report route's own outcomes
// inside the state lock.
var (
	errReportUnknown = errors.New("unknown package request")
	errReportRevoked = errors.New("revoked")
)

// packagesReport takes POST /v1/agent/packages/report: a machine's report of
// one of its requests' current state (section 8). It is served on the child
// listener only, behind withAgent (401 revoked, 503 when the hub cannot
// check, lockout), and performs no cap check: a report only narrows or ends
// a request the hub issued to that enrollment, and a running install must
// still report after the grant was removed (decision 42).
//
// Each machine has a report budget (takePackagesReport): beyond it the
// answer is 429 with Retry-After, before the body is read or the state lock
// taken, and the child backs off.
//
// The body is strict JSON of at most pkgrequest.MaxReportBytes (400 over).
// Under the state lock: 401 when the machine was revoked or enrolled again
// since; 404 for a request id the hub never issued, issued to another
// machine or an earlier enrollment, or a held draft; an exact repeat of the
// last accepted report (same rev, same content) is answered 204 and changes
// nothing; then pkgrequest.ValidateReport against the mirror (400 for
// ErrReportInvalid, 409 for ErrReportConflict, nothing stored); then the
// mirror takes it with the hub's own times (child times are never read) and
// the packages.* events it earns are emitted (packagesEvents). 503 with
// Retry-After when the state lock is held or a state file cannot be read.
func (h *Hub) packagesReport(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	if wait := h.takePackagesReport(a); wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "too many package request reports, try again later")
		return
	}
	rep, ok := decodeReport(w, r)
	if !ok {
		return
	}
	b, _ := json.Marshal(rep)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	now := h.now().UTC()
	repeat := false
	var vErr error
	err := h.updatePackages(func(agents []AgentRecord, m *pkgMirror) (bool, []pkgEvent, error) {
		if _, ok := sameEnrollment(agents, a); !ok {
			return false, nil, errReportRevoked
		}
		rec := m.Machines[a.Name].find(rep.RequestID, enrollmentOf(a))
		if rec == nil || rec.State == pkgrequest.StateHeld {
			return false, nil, errReportUnknown
		}
		if rec.ReportHash != "" && rec.Rev == rep.Rev && rec.ReportHash == hash {
			repeat = true
			return false, nil, nil
		}
		prev := pkgrequest.Report{RequestID: rec.ID, Rev: rec.Rev, State: rec.State, Reason: rec.Reason, Approved: rec.Approved, Plan: rec.Plan}
		if err := pkgrequest.ValidateReport(rep, &prev); err != nil {
			vErr = err
			return false, nil, err
		}
		rec.setState(rep.State, rep.Reason, now)
		rec.Rev, rec.ReportHash, rec.Approved = rep.Rev, hash, rep.Approved
		rec.LastHeardAt, rec.Unconfirmed = now, false
		if rep.Plan != nil {
			rec.Plan = rep.Plan
		}
		if rep.Result != nil {
			rec.Result = rep.Result
		}
		return true, packagesEvents(a.Name, rec), nil
	})
	short := shortRequestID(rep.RequestID)
	switch {
	case err == nil && repeat:
		w.WriteHeader(http.StatusNoContent)
	case err == nil:
		h.log.Printf("agent=%s packages request=%s report rev=%d state=%s reason=%s approved=%v", a.Name, short, rep.Rev, rep.State, rep.Reason, rep.Approved)
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errReportRevoked):
		writeError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, errReportUnknown):
		h.log.Printf("agent=%s packages report for a request it was not sent: refused", a.Name)
		writeError(w, http.StatusNotFound, "unknown package request")
	case vErr != nil && errors.Is(err, pkgrequest.ErrReportConflict):
		// The error names fields and known states only, never child text.
		h.log.Printf("agent=%s packages request=%s report refused (409): %v", a.Name, short, err)
		writeError(w, http.StatusConflict, pkgrequest.ErrReportConflict.Error())
	case vErr != nil:
		h.log.Printf("agent=%s packages request=%s report refused (400): %v", a.Name, short, err)
		writeError(w, http.StatusBadRequest, pkgrequest.ErrReportInvalid.Error())
	default:
		h.log.Printf("agent=%s packages request=%s: the report could not be recorded (state files busy or unreadable)", a.Name, short)
		w.Header().Set("Retry-After", fmt.Sprint(int(lockWait.Seconds())))
		writeError(w, http.StatusServiceUnavailable, "the parent cannot record the report right now; try again later")
	}
}

// The package report budget. Every accepted report takes the hub state lock
// and rewrites package-requests.json (with a plan of up to
// pkgrequest.MaxReportBytes), and ValidateReport accepts the same state again
// with a growing rev, so an enrolled child, compromised or broken, must not
// be able to make the hub rewrite its state without bound. An honest child
// sends one report per change of a record (planning, the plan, the approval,
// the end: a few per request, one request open at a time), plus its retries.
const (
	// packagesReportBurst is how many reports a machine may send at once:
	// enough for an agent that comes back with a backlog to send most of it
	// in one pass.
	packagesReportBurst = 20
	// packagesReportEvery is how often a machine earns one more report, up
	// to the burst.
	packagesReportEvery = 3 * time.Second
)

// reportBudget is one machine name's package report budget (Hub.reports), a
// token bucket like the inventory upload budget (uploadBudget):
// packagesReportBurst at first, one more every packagesReportEvery up to the
// burst. It belongs to one enrollment of the name (enrollmentOf), and
// forgetMachine (revoke) and machineLeft (agent leave) drop it with the
// upload budget, so a machine enrolled anew under the name starts with a
// full budget and the map keeps no entry for a name that is gone.
type reportBudget struct {
	enrollment string
	uploadBudget
}

// takePackagesReport spends one report of the budget of a's enrollment. It
// returns 0 when the report may go ahead, otherwise how long until the next
// one may.
func (h *Hub) takePackagesReport(a AgentRecord) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	enrollment := enrollmentOf(a)
	b := h.reports[a.Name]
	if b == nil || b.enrollment != enrollment {
		b = &reportBudget{enrollment: enrollment, uploadBudget: uploadBudget{tokens: packagesReportBurst, at: now}}
		h.reports[a.Name] = b
	} else if elapsed := now.Sub(b.at); elapsed > 0 {
		b.tokens = min(packagesReportBurst, b.tokens+float64(elapsed)/float64(packagesReportEvery))
	}
	b.at = now
	if b.tokens >= 1 {
		b.tokens--
		return 0
	}
	return time.Duration((1 - b.tokens) * float64(packagesReportEvery))
}

// decodeReport reads a report body: strict JSON (unknown keys refused, one
// value) of at most pkgrequest.MaxReportBytes, with a well-formed request
// id. Anything else is answered 400 here.
func decodeReport(w http.ResponseWriter, r *http.Request) (pkgrequest.Report, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, pkgrequest.MaxReportBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var rep pkgrequest.Report
	err := dec.Decode(&rep)
	if err == nil && dec.More() {
		err = errors.New("trailing data")
	}
	if err == nil {
		_, err = io.Copy(io.Discard, r.Body)
	}
	if err != nil || !pkgrequest.ValidRequestID(rep.RequestID) {
		writeError(w, http.StatusBadRequest, pkgrequest.ErrReportInvalid.Error())
		return pkgrequest.Report{}, false
	}
	return rep, true
}

// packagesEvents returns the packages.* events r earns after an accepted
// report, each at most once per record (r.Events, saved with the mirror),
// in their order (section 8):
//
//   - packages.requested when the record first reaches awaiting_approval
//     (or is first seen approved: an approval needs the plan the hub
//     acknowledged, so it always follows);
//   - packages.approved when it is first seen approved, running or final;
//   - packages.finished on finished (nothing_to_install and needs_person
//     included), packages.failed on failed, rejected, expired, cancelled and
//     plan_changed, with the fixed text of the state and reason as error.
//
// The payload is machine, request and state (and error); never a name.
func packagesEvents(machine string, r *pkgRecord) []pkgEvent {
	fields := func() map[string]string {
		return map[string]string{"machine": machine, "request": r.ID, "state": r.State}
	}
	var evs []pkgEvent
	if !r.Events.Requested && (r.State == pkgrequest.StateAwaitingApproval || r.Approved) {
		r.Events.Requested = true
		evs = append(evs, pkgEvent{"packages.requested", fields()})
	}
	if !r.Events.Approved && r.Approved {
		r.Events.Approved = true
		evs = append(evs, pkgEvent{"packages.approved", fields()})
	}
	if !r.Events.Ended && pkgrequest.IsFinal(r.State) {
		r.Events.Ended = true
		if r.State == pkgrequest.StateFinished {
			evs = append(evs, pkgEvent{"packages.finished", fields()})
		} else {
			f := fields()
			f["error"] = cleanText(pkgrequest.Message(r.State, r.Reason), maxEventErrorBytes)
			evs = append(evs, pkgEvent{"packages.failed", f})
		}
	}
	return evs
}
