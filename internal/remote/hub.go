package remote

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// PackagesPlanner is the planner agents use for package requests (admin
// panel phase F). commands/envmgr/packages_planner.go sets it in an init()
// to internal/packages/remoteplan's planner, so internal/remote never
// imports the package code (TestRemoteDoesNotDependOnPackages). nil, as in
// tests that do not set it, answers every packages job
// packages_unavailable.
var PackagesPlanner pkgrequest.Planner

var (
	// ErrAgentOffline means the child is not connected to the hub right now.
	ErrAgentOffline = errors.New("agent is offline (not connected to this parent)")
	// ErrRelayTimeout means the child did not answer in time.
	ErrRelayTimeout = errors.New("agent did not answer in time")
	// ErrAgentReadOnly means the parent only has read access to the child.
	ErrAgentReadOnly = errors.New("agent was enrolled read-only; mutations are refused")
	// ErrAgentNoHosts means the child was not enrolled with the hosts grant.
	ErrAgentNoHosts = errors.New("agent was not granted hosts editing (revoke it and re-invite with --allow-hosts)")
	// ErrAgentNoDotfiles means the hub's mirror of the child's dotfiles
	// allowance is absent: the person at the child has not run `envmgr agent
	// allow dotfiles` (or it was removed since).
	ErrAgentNoDotfiles = errors.New("dotfiles control was not allowed on this agent (run `envmgr agent allow dotfiles` on it)")
	// ErrAgentNoPackages means the hub's mirror of the child's packages
	// allowance is absent: the person at the child has not run `envmgr agent
	// allow packages` (or it was removed since). packages.cancel never needs
	// it.
	ErrAgentNoPackages = errors.New("package requests were not allowed on this agent (run `envmgr agent allow packages` on it)")
	// ErrAgentBusy means the agent cannot take the job now: its queue is
	// full, or a dotfiles job runs there (one at a time per machine).
	ErrAgentBusy = errors.New("agent is busy, try again")
	// ErrNotDelivered means a dotfiles or packages job waited
	// dotfilesQueueWait without a poll taking it; the hub withdrew it, so
	// nothing ran on the child.
	ErrNotDelivered = errors.New("the agent did not take the job in time; nothing was changed")
)

// dotfilesQueueWait is the longest a dotfiles or packages job waits in the
// queue for a poll to deliver it (a long-poll restart, an inventory upload);
// its run timeout (relayTimeoutFor) counts from delivery.
const dotfilesQueueWait = 30 * time.Second

// relayTimeoutFor is how long Relay waits for the answer to job: for a
// dotfiles or packages job its run timeout, counted from delivery
// (dotfiles_proto.go and packagesTimings, always longer than the child's
// deadline); for every other job the configured RelayTimeout, counted from
// enqueue.
func (h *Hub) relayTimeoutFor(job Job) time.Duration {
	if d := dotfilesRunTimeout(job.Op); d > 0 {
		return d
	}
	if d := packagesRunTimeout(job.Op); d > 0 {
		return d
	}
	return h.cfg.RelayTimeout
}

// packagesTiming is the time budget of one packages op (phase F, section 4):
// the child's deadline for the op (its context; planning itself runs later,
// in the background, under pkgrequest.PlanDeadline) and the hub's run
// timeout, counted from delivery, at least dotfilesMargin longer.
type packagesTiming struct {
	child time.Duration
	hub   time.Duration
}

var packagesTimings = map[string]packagesTiming{
	OpPackagesOptions: {child: 20 * time.Second, hub: 30 * time.Second},
	OpPackagesRequest: {child: 20 * time.Second, hub: 30 * time.Second},
	OpPackagesCancel:  {child: 10 * time.Second, hub: 20 * time.Second},
}

// packagesChildDeadline is the child's deadline for op; 0 for an op that is
// not a packages op.
func packagesChildDeadline(op string) time.Duration { return packagesTimings[op].child }

// packagesRunTimeout is the hub's run timeout for op, counted from delivery;
// 0 for an op that is not a packages op.
func packagesRunTimeout(op string) time.Duration { return packagesTimings[op].hub }

// twoPhaseRelay reports whether Relay waits for j with two timers
// (awaitDotfiles): dotfiles and packages jobs wait at most dotfilesQueueWait
// in the queue, then their run timeout from delivery. Only a dotfiles job
// also becomes the machine's job in hand (admit).
func (j Job) twoPhaseRelay() bool { return j.IsDotfiles() || j.IsPackages() }

// HubConfig configures a Hub.
type HubConfig struct {
	State  *HubState
	Label  string      // shown to children as the parent's name (default: hostname)
	Logger *log.Logger // nil discards logs
	// MaxAuthFailures per IP before exponential lockout (default 5).
	MaxAuthFailures int
	PollTimeout     time.Duration // long-poll hold time (default 25s)
	RelayTimeout    time.Duration // wait for a child's answer (default 15s)
	// OfflineAfter: a child with no open poll for this long is offline (default 10s).
	OfflineAfter time.Duration
	// Notifier receives outgoing webhook events (phase D). It may be nil:
	// every emit is nil-safe and drops the event silently. Emit must not
	// block or call back into the hub: the hub emits its own events (presence,
	// job results, inventory) under its lock, so they leave in the order of
	// what they report (see pollBegins).
	Notifier webhooks.Notifier
	now      func() time.Time
	// afterFunc schedules the offline checks, the trailing inventory events
	// and the end of the window of a write whose caller left (callerGone)
	// (default time.AfterFunc); tests replace it to fire timers by hand.
	afterFunc func(time.Duration, func()) hubTimer
	// inventoryEventEvery throttles machine.inventory_changed (default
	// inventoryEventEvery).
	inventoryEventEvery time.Duration
}

// Hub relays allow-listed profile operations from the local parent CLI to
// enrolled children over their outbound long-poll connections.
type Hub struct {
	cfg     HubConfig
	state   *HubState
	log     *log.Logger
	limiter *authLimiter
	now     func() time.Time

	notifier webhooks.Notifier

	mu    sync.Mutex
	conns map[string]*agentConn
	jobs  map[string]*pendingJob
	seen  map[string]time.Time
	// invEvents throttles machine.inventory_changed per machine.
	invEvents map[string]*inventoryEvents
	// uploads limits inventory uploads per machine (hub_uploads.go).
	uploads map[string]*uploadBudget
	// stopped is set by stopTimers: no timer is armed and no timer event is
	// emitted after it.
	stopped bool
}

const revokeCheckInterval = 2 * time.Second

// agentConn is the hub's in-memory view of one machine name: its job queue,
// its open polls and its presence (hub_presence.go). Guarded by Hub.mu.
type agentConn struct {
	queue    chan *pendingJob
	polling  int
	lastPoll time.Time

	presence presence
	// offline is the pending offline check, armed when the last open poll
	// ends and stopped when a poll starts: at most one per machine.
	offline hubTimer
	// offlineGen identifies the armed check; a check that fires after it was
	// cancelled or replaced finds a newer value and does nothing.
	offlineGen uint64

	// dotfilesJob is the id of the dotfiles job the machine has in hand, ""
	// when none: one at a time per machine (decision 18). While it is set,
	// every other relay to the machine gets ErrAgentBusy, the machine counts
	// as online (a job may run for up to 90 s without a poll) and no
	// machine.offline is emitted; endDotfilesJob clears it.
	dotfilesJob string
}

type pendingJob struct {
	job   Job
	agent string
	done  chan Result
	// delivered is set under Hub.mu when a poll hands the job to the child:
	// from then on the child may have acted on it.
	delivered bool
	// deliveredCh is closed when delivered is set (dotfiles and packages jobs
	// only, twoPhaseRelay; nil otherwise): their run timeout counts from
	// delivery.
	deliveredCh chan struct{}
}

// NewHub validates cfg and returns a Hub.
func NewHub(cfg HubConfig) (*Hub, error) {
	if cfg.State == nil {
		return nil, errors.New("remote: nil hub state")
	}
	if cfg.Logger == nil {
		cfg.Logger = discardLogger()
	}
	if cfg.MaxAuthFailures <= 0 {
		cfg.MaxAuthFailures = 5
	}
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = 25 * time.Second
	}
	if cfg.RelayTimeout <= 0 {
		cfg.RelayTimeout = 15 * time.Second
	}
	if cfg.OfflineAfter <= 0 {
		cfg.OfflineAfter = 10 * time.Second
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.afterFunc == nil {
		cfg.afterFunc = realAfterFunc
	}
	if cfg.inventoryEventEvery <= 0 {
		cfg.inventoryEventEvery = inventoryEventEvery
	}
	if cfg.Label == "" {
		cfg.Label, _ = os.Hostname()
	}
	return &Hub{
		cfg:       cfg,
		state:     cfg.State,
		log:       cfg.Logger,
		limiter:   newAuthLimiter(cfg.MaxAuthFailures, cfg.now),
		now:       cfg.now,
		notifier:  cfg.Notifier,
		conns:     map[string]*agentConn{},
		jobs:      map[string]*pendingJob{},
		seen:      cfg.State.LastSeen(),
		invEvents: map[string]*inventoryEvents{},
		uploads:   map[string]*uploadBudget{},
	}, nil
}

// emit fires one webhook event; nil-safe (no notifier configured: dropped).
// fields carry ids and NAMES only, never values or secret references.
func (h *Hub) emit(event string, fields map[string]string) {
	if h.notifier == nil {
		return
	}
	h.notifier.Emit(event, fields)
}

// Emit exposes one webhook event to the web layer (phase D). Nil-safe: a nil
// hub or nil notifier drops the event. Fields carry ids and NAMES only,
// never values or secret references.
func (h *Hub) Emit(event string, fields map[string]string) {
	if h == nil {
		return
	}
	h.emit(event, fields)
}

// Notifier returns the webhook notifier the hub was started with, or nil.
// The web API type-asserts it to webhooks.Resender to re-queue a delivery
// through the running dispatcher.
func (h *Hub) Notifier() webhooks.Notifier {
	if h == nil {
		return nil
	}
	return h.cfg.Notifier
}

// PublicHandler serves the network-facing API used by children.
func (h *Hub) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/enroll", h.enroll)
	mux.HandleFunc("GET /v1/agent/poll", h.withAgent(h.poll))
	mux.HandleFunc("POST /v1/agent/result/{id}", h.withAgent(h.result))
	mux.HandleFunc("GET /v1/agent/ping", h.withAgent(h.ping))
	mux.HandleFunc("POST /v1/agent/leave", h.withAgent(h.leave))
	mux.HandleFunc("POST /v1/agent/inventory", h.withAgent(h.uploadInventory))
	mux.HandleFunc("POST /v1/agent/caps", h.withAgent(h.agentCaps))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	return mux
}

func (h *Hub) rateLimited(w http.ResponseWriter, ip string) bool {
	if wait := h.limiter.blocked(ip); wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "too many requests")
		return true
	}
	return false
}

type enrollRequest struct {
	Secret string `json:"secret"`
	Name   string `json:"name,omitempty"`
}

// EnrollResponse is returned once to a child that enrolled successfully.
type EnrollResponse struct {
	Name       string   `json:"name"`
	Role       Role     `json:"role"`
	Caps       []string `json:"caps,omitempty"`
	Credential string   `json:"credential"`
	Parent     string   `json:"parent"`
}

func (h *Hub) enroll(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if h.rateLimited(w, ip) {
		return
	}
	var req enrollRequest
	if !decodeBody(w, r, &req) {
		h.limiter.fail(ip)
		return
	}
	rec, cred, err := h.state.Enroll(req.Secret, req.Name)
	switch {
	case errors.Is(err, ErrUnauthorized):
		h.limiter.fail(ip)
		h.log.Printf("enroll failure from %s", ip)
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	case errors.Is(err, ErrNameTaken):
		writeError(w, http.StatusConflict, "agent name already in use; join with another --name")
		return
	case err != nil:
		h.log.Printf("enroll error from %s: %v", ip, err)
		writeError(w, http.StatusBadRequest, "enrollment failed")
		return
	}
	h.limiter.success(ip)
	// The name may have belonged to a revoked machine: the new one starts
	// with nothing the hub remembered about that one.
	h.forgetMachine(rec.Name)
	h.log.Printf("agent=%s enrolled (role %s, caps %v) from %s", rec.Name, rec.Role, rec.Caps, ip)
	writeJSON(w, http.StatusOK, EnrollResponse{Name: rec.Name, Role: rec.Role, Caps: rec.Caps, Credential: cred, Parent: h.cfg.Label})
}

type agentHandler func(w http.ResponseWriter, r *http.Request, a AgentRecord)

func (h *Hub) withAgent(next agentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if h.rateLimited(w, ip) {
			return
		}
		a, err := h.state.AuthenticateAgent(bearer(r))
		if err != nil {
			if !errors.Is(err, ErrUnauthorized) {
				h.authUnavailable(w, err)
				return
			}
			h.limiter.fail(ip)
			h.log.Printf("auth failure from %s %s", ip, r.URL.EscapedPath())
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		h.limiter.success(ip)
		h.touch(a.Name)
		next(w, r, a)
	}
}

// authUnavailable denies a request whose credential could not be checked. It
// must not answer 401: a child takes that as a revocation and stops for good.
func (h *Hub) authUnavailable(w http.ResponseWriter, err error) {
	h.log.Printf("agents file unreadable, denying: %v", err)
	writeError(w, http.StatusServiceUnavailable, "the parent cannot check this agent right now")
}

// stillEnrolled re-checks the credential of an open long-poll. When it returns
// false the request has been answered.
func (h *Hub) stillEnrolled(w http.ResponseWriter, cred, name string) bool {
	cur, err := h.state.AuthenticateAgent(cred)
	switch {
	case err != nil && !errors.Is(err, ErrUnauthorized):
		h.authUnavailable(w, err)
	case err != nil || cur.Name != name:
		writeError(w, http.StatusUnauthorized, "unauthorized")
	default:
		return true
	}
	return false
}

func (h *Hub) touch(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UTC()
	if prev, ok := h.seen[name]; ok && now.Sub(prev) < time.Minute {
		return
	}
	h.seen[name] = now
	cp := make(map[string]time.Time, len(h.seen))
	for k, v := range h.seen {
		cp[k] = v
	}
	if err := h.state.writeSeen(cp); err != nil {
		h.log.Printf("could not record lastSeen: %v", err)
	}
}

func (h *Hub) conn(name string) *agentConn {
	c := h.conns[name]
	if c == nil {
		c = &agentConn{queue: make(chan *pendingJob, 8)}
		h.conns[name] = c
	}
	return c
}

// poll holds a child's long-poll open until a job for it arrives, the poll
// times out or the child is revoked. Its start and end drive the machine's
// presence (pollBegins, pollEnds).
func (h *Hub) poll(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	cred := bearer(r)
	c := h.pollBegins(a.Name)
	defer h.pollEnds(a.Name, c)
	timer := time.NewTimer(h.cfg.PollTimeout)
	defer timer.Stop()
	// A revoke made by the CLI (file change) ends an open long-poll quickly.
	recheck := time.NewTicker(revokeCheckInterval)
	defer recheck.Stop()
	for {
		select {
		case <-recheck.C:
			if !h.stillEnrolled(w, cred, a.Name) {
				return
			}
			continue
		case pj := <-c.queue:
			if !h.stillPending(pj) {
				continue // the waiting parent gave up
			}
			// Re-check the credential: a revoke during the long-poll wins.
			if !h.stillEnrolled(w, cred, a.Name) {
				h.finish(pj, Result{Error: "agent not authorized (revoked, or the parent could not check it)"})
				return
			}
			if !h.markDelivered(pj) {
				continue // the relay gave up meanwhile
			}
			writeJSON(w, http.StatusOK, pj.job)
			return
		case <-timer.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

// stillPending reports whether pj still waits for an answer.
func (h *Hub) stillPending(pj *pendingJob) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.jobs[pj.job.ID] == pj
}

// markDelivered records that a poll hands pj to the child, unless the job
// was claimed meanwhile (a dotfiles job withdrawn after its queue wait is
// then never handed over, so nothing ran). It starts a dotfiles job's run
// timeout (deliveredCh).
func (h *Hub) markDelivered(pj *pendingJob) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] != pj {
		return false
	}
	if !pj.delivered {
		pj.delivered = true
		if pj.deliveredCh != nil {
			close(pj.deliveredCh)
		}
	}
	return true
}

// finish answers a pending job with res unless someone claimed it already.
// It fires no event: nothing reached the child.
func (h *Hub) finish(pj *pendingJob, res Result) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] == pj {
		delete(h.jobs, pj.job.ID)
		pj.deliver(res)
	}
}

// result takes a child's answer to one of its own jobs. The answer is cleaned
// first (the child is untrusted), then the job is claimed atomically: only
// the first answer fires webhook events and reaches the waiting relay; a
// later one for the same job gets 404 and changes nothing. The relay gets
// the answer last, after the events and the log lines, so whoever acts on
// the relay's return finds both already written; the log is written outside
// the hub's lock.
//
// The answer to a dotfiles job is checked against the job first
// (checkDotfilesAnswer, outside h.mu: a short hold only reads which job it
// is) and replaced by what the hub accepted, with the hub's fixed text; one
// that fails becomes CodeInvalidAnswer. A not_granted answer drops the hub's
// mirror of the dotfiles allowance, after h.mu is released (the state lock
// may wait) and before the relay gets the answer. On the answer to any other
// job a dotfiles block is dropped, and a packages block on the answer to any
// job that is not a packages job, so the hub passes on exactly what it
// accepted before phases E and F.
func (h *Hub) result(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	id := r.PathValue("id")
	var res Result
	if !decodeBody(w, r, &res) {
		return
	}
	dropped := res.Profile != nil && res.Profile.HasSecrets()
	res = cleanChildResult(res)
	job, ok := h.pendingJobOf(id, a.Name)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown job")
		return
	}
	var invalid error
	if job.IsDotfiles() {
		res, invalid = checkDotfilesAnswer(job, res)
	} else {
		res.Dotfiles = nil
	}
	if !job.IsPackages() {
		res.Packages = nil
	}
	h.mu.Lock()
	pj := h.takeLocked(id, a.Name)
	if pj != nil {
		h.emitResultLocked(a.Name, pj.job, res)
		if res.OK && pj.job.changesChild() {
			h.creditUploadLocked(a.Name) // the child reports its new state next
		}
	}
	h.mu.Unlock()
	if pj == nil {
		writeError(w, http.StatusNotFound, "unknown job") // claimed meanwhile
		return
	}
	h.logResult(a.Name, pj.job, res)
	if invalid != nil {
		// The error names fields and positions only, never the child's text.
		h.log.Printf("agent=%s op=%s answered with an invalid dotfiles answer; refused: %v", a.Name, pj.job.Op, invalid)
	}
	if dropped {
		h.log.Printf("agent=%s answered with secret references; dropped", a.Name)
	}
	if pj.job.IsDotfiles() && res.Code == CodeNotGranted {
		h.dropDotfilesMirror(a)
	}
	pj.deliver(res)
	w.WriteHeader(http.StatusNoContent)
}

// pendingJobOf returns the job id of agent waits for an answer to, without
// claiming it.
func (h *Hub) pendingJobOf(id, agent string) (Job, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pj := h.jobs[id]
	if pj == nil || pj.agent != agent {
		return Job{}, false
	}
	return pj.job, true
}

// dropDotfilesMirror removes the hub's mirror of the dotfiles allowance of a,
// which answered not_granted: the person at the machine took it back (or
// never gave it to this enrollment). Never called under h.mu.
func (h *Hub) dropDotfilesMirror(a AgentRecord) {
	if err := h.state.SetLocalCap(a, CapDotfiles, false); err != nil {
		h.log.Printf("agent=%s answered not_granted, but the dotfiles mirror could not be dropped: %v", a.Name, err)
		return
	}
	h.log.Printf("agent=%s answered not_granted: the dotfiles mirror is dropped", a.Name)
}

// logResult logs one answered job: names and flags only, never a value. A
// dotfiles line holds what the hub checked: the code, the plan id's first 12
// hex digits, the mode and counts, never an entry, a path or child text.
func (h *Hub) logResult(agent string, job Job, res Result) {
	ok := res.OK
	switch {
	case job.Op == OpReveal:
		// Never log the revealed value; log only metadata.
		h.log.Printf("agent=%s op=reveal profile=%q variable=%q ok=%v", agent, job.Args.Profile, job.Args.Var, ok)
	case job.IsHosts():
		h.log.Printf("agent=%s op=%s profile=%q group=%q hostnames=%v dryRun=%v ok=%v", agent, job.Op, job.Args.Profile, job.Args.Group, job.Args.Hostnames, job.Args.DryRun, ok)
	case job.IsDotfiles():
		h.log.Printf("agent=%s op=%s %s", agent, job.Op, dotfilesLogSummary(job, res))
	default:
		h.log.Printf("agent=%s op=%s profile=%q ok=%v", agent, job.Op, job.Args.Profile, ok)
	}
}

// dotfilesLogSummary sums up a checked dotfiles answer for the hub log.
func dotfilesLogSummary(job Job, res Result) string {
	code := res.Code
	if code == "" {
		code = "-"
	}
	s := fmt.Sprintf("ok=%v code=%s", res.OK, code)
	d := res.Dotfiles
	plan, mode := job.Args.PlanID, ""
	if job.Op == OpDotfilesPlan || job.Op == OpDotfilesLink {
		mode = dotfilesModeOf(job.Args.Copy)
	}
	if d != nil && d.PlanID != "" {
		plan = d.PlanID
	}
	if len(plan) > dotfilesShortHex {
		plan = plan[:dotfilesShortHex]
	}
	if plan != "" {
		s += " plan=" + plan
	}
	if mode != "" {
		s += " mode=" + mode
	}
	if job.Op == OpDotfilesUnlink {
		s += fmt.Sprintf(" dryRun=%v", job.Args.DryRun)
	}
	if d == nil {
		return s
	}
	changed, failed := 0, 0
	for _, e := range d.Entries {
		if job.changesChild() && isDotfilesChangeOp(e.Op) {
			changed++ // a dry-run unlink says "unlinked" too
		}
		if e.Failed {
			failed++
		}
	}
	s += fmt.Sprintf(" entries=%d changed=%d failed=%d", len(d.Entries), changed, failed)
	if d.Pulled != nil {
		s += fmt.Sprintf(" from=%s to=%s", d.Pulled.From, d.Pulled.To)
	}
	return s
}

// AgentInfo is what /v1/agent/ping returns to a child.
type AgentInfo struct {
	Name   string   `json:"name"`
	Role   Role     `json:"role"`
	Caps   []string `json:"caps,omitempty"`
	Parent string   `json:"parent"`
}

func (h *Hub) ping(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	writeJSON(w, http.StatusOK, AgentInfo{Name: a.Name, Role: a.Role, Caps: a.Caps, Parent: h.cfg.Label})
}

// capsRequest is the body of POST /v1/agent/caps: a child announcing that
// the person at it allowed or took back a child-local capability. Both
// fields are required.
type capsRequest struct {
	Cap     string `json:"cap"`
	Allowed *bool  `json:"allowed"`
}

// agentCaps records a child's announcement of a child-local allowance
// (`envmgr agent allow|deny dotfiles|packages`) in the hub's mirror
// (SetLocalCap). It accepts only LocalCaps: a child can never add an invite
// grant this way, and nothing else (web, admin loopback, token) can add a cap
// at all. The enrollment is checked again under the state lock: a machine
// revoked or re-enrolled under its name since the request was authenticated
// gets 401 and nothing changes. It emits no webhook.
func (h *Hub) agentCaps(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	var req capsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Allowed == nil {
		writeError(w, http.StatusBadRequest, "missing allowed")
		return
	}
	if !IsLocalCap(req.Cap) {
		writeError(w, http.StatusBadRequest, "only a capability the child allows itself (dotfiles or packages) can be set here")
		return
	}
	err := h.state.SetLocalCap(a, req.Cap, *req.Allowed)
	switch {
	case errors.Is(err, ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	case err != nil:
		h.log.Printf("agent=%s cap %s: could not record the change: %v", a.Name, req.Cap, err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	verb := "allowed"
	if !*req.Allowed {
		verb = "took back"
	}
	h.log.Printf("agent=%s %s %s on the machine", a.Name, verb, req.Cap)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Hub) leave(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	err := h.state.Revoke(a.Name)
	switch {
	case errors.Is(err, ErrCleanupIncomplete):
		// The agent is gone; only its tags or inventory stayed behind.
		h.log.Printf("agent=%s left: %v", a.Name, err)
		h.machineLeft(a.Name)
		w.WriteHeader(http.StatusNoContent)
		return
	case err != nil && !errors.Is(err, ErrAgentNotFound):
		h.log.Printf("agent=%s leave failed: %v", a.Name, err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.machineLeft(a.Name)
	h.log.Printf("agent=%s left", a.Name)
	w.WriteHeader(http.StatusNoContent)
}

// uploadInventory accepts an unsolicited inventory report from a child that
// holds CapInventory, within the machine's upload budget (429 with
// Retry-After beyond it; hub_uploads.go). The hub computes the content hash
// itself (the child's hash is overwritten, never trusted) and decides from
// it whether the stored inventory changed; machine.inventory_changed is
// throttled per machine (inventoryChanged). Every accepted upload is stored,
// so the stored copy and its collectedAt stay current.
func (h *Hub) uploadInventory(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	if !HasCap(a.Caps, CapInventory) {
		writeError(w, http.StatusForbidden, "inventory was not granted to this agent")
		return
	}
	h.mu.Lock()
	wait := h.takeUploadLocked(a.Name)
	h.mu.Unlock()
	if wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "too many inventory uploads, try again later")
		return
	}
	var inv InventoryResult
	if !decodeBody(w, r, &inv) {
		return
	}
	inv.Hash = computeInventoryHash(inv)
	changed, err := h.state.saveUploadedInventory(a, inv)
	switch {
	case errors.Is(err, ErrUnauthorized):
		// Revoked (or replaced) since the request was authenticated.
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	case errors.Is(err, errInventoryNotGranted):
		writeError(w, http.StatusForbidden, "inventory was not granted to this agent")
		return
	case err != nil:
		h.log.Printf("agent=%s inventory save failed: %v", a.Name, err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if changed {
		h.inventoryChanged(a.Name)
	}
	h.log.Printf("agent=%s inventory uploaded (hash=%s changed=%v)", a.Name, inv.Hash, changed)
	w.WriteHeader(http.StatusNoContent)
}

// AgentStatus is one row of the admin agent listing.
type AgentStatus struct {
	Name       string     `json:"name"`
	Role       Role       `json:"role"`
	Caps       []string   `json:"caps,omitempty"`
	EnrolledAt time.Time  `json:"enrolledAt"`
	LastSeen   *time.Time `json:"lastSeen,omitempty"`
	Online     bool       `json:"online"`
}

// State returns the underlying HubState for read access by the web layer.
func (h *Hub) State() *HubState { return h.state }

// Status lists enrolled agents with their connection state.
func (h *Hub) Status() ([]AgentStatus, error) {
	agents, err := h.state.Agents()
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]AgentStatus, 0, len(agents))
	for _, a := range agents {
		s := AgentStatus{Name: a.Name, Role: a.Role, Caps: a.Caps, EnrolledAt: a.EnrolledAt, Online: h.onlineLocked(a.Name)}
		if t, ok := h.seen[a.Name]; ok && !t.Before(a.EnrolledAt) {
			t := t
			s.LastSeen = &t
		}
		out = append(out, s)
	}
	return out, nil
}

// onlineLocked reports whether name counts as connected: a poll is open, the
// last one ended inside the grace window, or a dotfiles job is in hand (the
// child does not poll while it runs one).
func (h *Hub) onlineLocked(name string) bool {
	c := h.conns[name]
	return c != nil && (c.dotfilesJob != "" || c.polling > 0 || h.now().Sub(c.lastPoll) < h.cfg.OfflineAfter)
}

// Relay sends job to the named agent and waits for its answer. A relay that
// ends before anything reached the child (offline, busy, or a caller that
// stopped waiting before a poll took the job) fires no event. A job that may
// change the child (changesChild) and that the child was handed is accounted
// for whether or not the caller still waits: the child's answer fires its
// events (result), and when none comes within its timeout, operation.failed
// says so (timedOut; callerGone for a caller that left, drainDotfiles for a
// dotfiles job).
//
// A machine takes one dotfiles job at a time (decision 18): while one is in
// hand, every other relay to the machine, dotfiles or not, gets ErrAgentBusy
// at once and nothing is queued, rather than waiting behind it, timing out
// at the hub and running on the child later. A dotfiles or packages job has
// two timers (twoPhaseRelay, awaitDotfiles): at most dotfilesQueueWait in the
// queue (ErrNotDelivered after it: nothing ran), then its run timeout from
// delivery. Every other job waits RelayTimeout from enqueue. A packages job
// never becomes the job in hand (it is short).
func (h *Hub) Relay(ctx context.Context, agent string, job Job) (Result, error) {
	if err := job.Validate(); err != nil {
		return Result{}, err
	}
	rec, err := h.state.Agent(agent)
	if err != nil {
		return Result{}, err
	}
	if job.IsHosts() && !HasCap(rec.Caps, CapHosts) {
		return Result{}, ErrAgentNoHosts
	}
	if job.Op == OpInventory && !HasCap(rec.Caps, CapInventory) {
		return Result{}, ErrAgentNoInventory
	}
	if job.IsDotfiles() && !HasCap(rec.Caps, CapDotfiles) {
		return Result{}, ErrAgentNoDotfiles
	}
	if job.Mutates() && rec.Role != RoleReadWrite {
		return Result{}, ErrAgentReadOnly
	}
	job.ID = randomID(16)
	pj := &pendingJob{job: job, agent: rec.Name, done: make(chan Result, 1)}
	if job.twoPhaseRelay() {
		pj.deliveredCh = make(chan struct{})
	}
	c, err := h.admit(pj)
	if err != nil {
		return Result{}, err
	}
	if job.twoPhaseRelay() {
		return h.awaitDotfiles(ctx, c, pj)
	}
	// No deferred abandon: a job the child was handed may outlive a caller
	// that leaves (callerGone); every other end claims it (result, timedOut).
	timeout := h.relayTimeoutFor(job)
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-pj.done:
		return res, nil
	case <-timer.C:
		return h.timedOut(pj)
	case <-ctx.Done():
		h.callerGone(pj, time.Until(deadline))
		return Result{}, ctx.Err()
	}
}

// admit queues pj for its machine, all under h.mu: ErrAgentBusy while the
// machine has a dotfiles job in hand or its queue is full, ErrAgentOffline
// when it is not connected. A dotfiles job becomes the machine's job in hand
// (endDotfilesJob ends it).
func (h *Hub) admit(pj *pendingJob) (*agentConn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.conns[pj.agent]; c != nil && c.dotfilesJob != "" {
		return nil, ErrAgentBusy
	}
	if !h.onlineLocked(pj.agent) {
		return nil, ErrAgentOffline
	}
	c := h.conn(pj.agent)
	select {
	case c.queue <- pj: // a poll that takes it waits for h.mu (stillPending)
	default:
		return nil, ErrAgentBusy
	}
	h.jobs[pj.job.ID] = pj
	if pj.job.IsDotfiles() {
		c.dotfilesJob = pj.job.ID
	}
	return c, nil
}

// awaitDotfiles waits for the answer to the dotfiles job pj that admit made
// c's job in hand, or to a packages job (twoPhaseRelay; never the job in
// hand, so endDotfilesJob leaves c alone for it). First the queue wait: a
// job no poll took within dotfilesQueueWait is withdrawn (ErrNotDelivered; a
// poll that finds it later never hands it over, so nothing ran). From
// delivery on, the run timeout of its op (relayTimeoutFor), always longer
// than the child's own deadline. A dotfiles job keeps the machine busy until
// it is over: answered, withdrawn, or timed out (timedOut). If ctx ends after
// delivery, Relay returns at once but the job stays pending until its answer
// or its run timeout (drainDotfiles; a dotfiles job keeps the machine busy
// meanwhile): the child may still be running it.
func (h *Hub) awaitDotfiles(ctx context.Context, c *agentConn, pj *pendingJob) (Result, error) {
	handedOff := false
	defer func() {
		if !handedOff {
			h.abandon(pj) // no-op once the job was claimed
			h.endDotfilesJob(c, pj)
		}
	}()
	queued, stopQueue := h.relayTimer(dotfilesQueueWait)
	select {
	case res := <-pj.done:
		stopQueue()
		return h.dotfilesAnswered(pj, res)
	case <-pj.deliveredCh:
		stopQueue()
	case <-queued:
		switch h.withdraw(pj) {
		case jobClaimed:
			return h.dotfilesAnswered(pj, <-pj.done)
		case jobWithdrawn:
			return Result{}, ErrNotDelivered
		}
		// Delivered just as the queue wait ended: the run timeout applies.
	case <-ctx.Done():
		stopQueue()
		if h.withdraw(pj) != jobDelivered {
			return Result{}, ctx.Err()
		}
		handedOff = true
		run, stopRun := h.relayTimer(h.relayTimeoutFor(pj.job))
		go h.drainDotfiles(c, pj, run, stopRun)
		return Result{}, ctx.Err()
	}
	run, stopRun := h.relayTimer(h.relayTimeoutFor(pj.job))
	select {
	case res := <-pj.done:
		stopRun()
		return h.dotfilesAnswered(pj, res)
	case <-run:
		return h.timedOut(pj)
	case <-ctx.Done():
		handedOff = true
		go h.drainDotfiles(c, pj, run, stopRun)
		return Result{}, ctx.Err()
	}
}

// jobState is what withdraw found.
type jobState int

const (
	jobClaimed   jobState = iota // answered meanwhile: the answer is (or will be) in done
	jobWithdrawn                 // never delivered: claimed by the caller, nothing ran
	jobDelivered                 // a poll handed it to the child: still pending
)

// withdraw claims pj unless it was answered or delivered meanwhile.
func (h *Hub) withdraw(pj *pendingJob) jobState {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.jobs[pj.job.ID] != pj:
		return jobClaimed
	case pj.delivered:
		return jobDelivered
	}
	delete(h.jobs, pj.job.ID)
	return jobWithdrawn
}

// dotfilesAnswered returns the answer to a dotfiles job. An answer to a job
// that was never delivered can only come from a poll that refused the child
// before handing it over (finish): nothing ran, so it is ErrNotDelivered.
func (h *Hub) dotfilesAnswered(pj *pendingJob, res Result) (Result, error) {
	h.mu.Lock()
	delivered := pj.delivered
	h.mu.Unlock()
	if !delivered {
		return Result{}, ErrNotDelivered
	}
	return res, nil
}

// drainDotfiles keeps a delivered dotfiles job, whose relay stopped waiting,
// as the machine's job in hand until the child answers (the answer still
// fires its events) or the run timeout ends it (timedOut).
func (h *Hub) drainDotfiles(c *agentConn, pj *pendingJob, run <-chan struct{}, stopRun func()) {
	defer h.endDotfilesJob(c, pj)
	defer stopRun()
	select {
	case <-pj.done:
	case <-run:
		_, _ = h.timedOut(pj)
	}
}

// relayTimer returns a channel closed after d, through HubConfig.afterFunc
// (tests fire it by hand), and the function that stops it. It is armed even
// on a stopped hub: a relay always ends.
func (h *Hub) relayTimer(d time.Duration) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	var once sync.Once
	t := h.cfg.afterFunc(d, func() { once.Do(func() { close(ch) }) })
	return ch, func() { t.Stop() }
}

// AdminHandler serves the loopback-only admin API used by the local parent
// CLI. Requests must come from a loopback address and carry adminToken.
func (h *Hub) AdminHandler(adminToken string) http.Handler {
	want := sha256.Sum256([]byte(adminToken))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/v1/agents", func(w http.ResponseWriter, r *http.Request) {
		st, err := h.Status()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /admin/v1/relay", func(w http.ResponseWriter, r *http.Request) {
		var req relayRequest
		if !decodeBody(w, r, &req) {
			return
		}
		if req.Job.IsDotfiles() {
			// Decision 19: no side door around the panel's TOTP re-check on
			// link; the loopback relay takes no dotfiles op at all.
			writeError(w, http.StatusBadRequest, "dotfiles operations are only available from the panel")
			return
		}
		if req.Job.IsPackages() {
			// Phase F decision 27: no side door around the panel's TOTP
			// re-check on send; the loopback relay takes no packages op at all
			// (options and cancel included), refused before anything is queued.
			writeError(w, http.StatusBadRequest, "package requests are only available from the panel")
			return
		}
		res, err := h.Relay(r.Context(), req.Agent, req.Job)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, res)
		case errors.Is(err, ErrAgentNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, ErrAgentOffline), errors.Is(err, ErrAgentBusy):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, ErrAgentReadOnly), errors.Is(err, ErrAgentNoHosts):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, ErrRelayTimeout):
			writeError(w, http.StatusGatewayTimeout, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
	})
	mux.HandleFunc("GET /admin/v1/inventory/{agent}", func(w http.ResponseWriter, r *http.Request) {
		agent := r.PathValue("agent")
		if agent == "" {
			writeError(w, http.StatusBadRequest, "missing agent name")
			return
		}
		inv, err := h.cfg.State.LoadInventory()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		result, ok := inv[agent]
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("no inventory for agent %q", agent))
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := net.ParseIP(clientIP(r)); ip == nil || !ip.IsLoopback() {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		got := sha256.Sum256([]byte(bearer(r)))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type relayRequest struct {
	Agent string `json:"agent"`
	Job   Job    `json:"job"`
}
