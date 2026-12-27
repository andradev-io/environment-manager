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
	// ErrRelayNoAnswer is the ErrRelayTimeout of a change the child was
	// handed (a poll took it) and did not answer in time: it may have been
	// applied. errors.Is(err, ErrRelayTimeout) holds for it.
	ErrRelayNoAnswer = fmt.Errorf("%w; the child was handed the job, so the change may have been applied", ErrRelayTimeout)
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
	// ErrAgentNoConfig: a config.* job for an agent whose hub mirror lacks the
	// child-local CapConfig allowance. Its text is the API's 403 body.
	ErrAgentNoConfig = errors.New("config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)")
	// ErrAgentBusy means the agent cannot take the job now: its queue is
	// full, or a dotfiles job runs there (ErrDotfilesBusy, which errors.Is
	// matches as ErrAgentBusy too).
	ErrAgentBusy = errors.New("agent is busy, try again")
	// ErrDotfilesBusy is the ErrAgentBusy of a machine that has a dotfiles
	// job in hand: one at a time per machine (decision 18). Its own text lets
	// a caller tell it from a full queue.
	ErrDotfilesBusy error = &busyError{text: "agent is busy with a dotfiles change, try again"}
	// ErrNotDelivered means a dotfiles or packages job waited
	// dotfilesQueueWait without a poll taking it; the hub withdrew it, so
	// nothing ran on the child.
	ErrNotDelivered = errors.New("the agent did not take the job in time; nothing was changed")
)

// busyError is a refusal that errors.Is matches as ErrAgentBusy, with a text
// that says why.
type busyError struct{ text string }

func (e *busyError) Error() string { return e.text }
func (e *busyError) Unwrap() error { return ErrAgentBusy }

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
	// InviteAddr is the host:port new invites tell a child to dial, when it
	// is not the listen address (`parent serve --addr-public`).
	InviteAddr string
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
	// invite is what new invites carry (SetInviteTarget).
	invite inviteTarget
	// invEvents throttles machine.inventory_changed per machine.
	invEvents map[string]*inventoryEvents
	// uploads limits inventory uploads per machine (hub_uploads.go).
	uploads map[string]*uploadBudget
	// reports limits package reports per machine (takePackagesReport,
	// hub_packages.go).
	reports map[string]*reportBudget
	// caps orders and limits the changes to each machine's dotfiles mirror
	// (capsStateOf).
	caps map[string]*capsState
	// seq numbers job deliveries and mirror stamps in the order h.mu saw
	// them (pendingJob.deliveredSeq, capsState.stamp).
	seq uint64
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
	// every other relay to the machine gets ErrDotfilesBusy, the machine counts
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
	// deliveredSeq is Hub.seq when delivered was set: a not_granted answer
	// drops the dotfiles or packages mirror only for a job delivered after
	// the mirror's last stamp (dropLocalCapMirror).
	deliveredSeq uint64
	// deliveredCh is closed when delivered is set (dotfiles and packages jobs
	// only, twoPhaseRelay; nil otherwise): their run timeout counts from
	// delivery.
	deliveredCh chan struct{}
	// refused is the hub's own refusal of a job a poll took off the queue
	// and did not hand over (refuseQueued), or of a packages answer that
	// failed its check (ErrPackagesInvalidAnswer, set by result); the relay
	// returns it as its error. It is set by whoever claimed the job, before
	// the job's only send on done, so the relay reads it after it received
	// from done (answer).
	refused error
}

// answer is the relay's return for the answer res (and err, from timedOut)
// of pj: the hub's own refusal when a poll refused the job, else res and err.
// Every return of Relay that follows an answer goes through it, the
// dotfiles paths included (dotfilesAnswered), so the refusal wins over
// ErrNotDelivered and a timeout.
func (pj *pendingJob) answer(res Result, err error) (Result, error) {
	if err == nil && pj.refused != nil {
		return Result{}, pj.refused
	}
	return res, err
}

// grantRefusal returns the hub's refusal of job for the agent whose current
// record is rec, or nil: a hosts job needs CapHosts, the inventory operation
// CapInventory, a dotfiles job the hub's mirror of the child's own allowance
// (CapDotfiles), packages.options and packages.request the mirror of the
// packages allowance (CapPackages; packages.cancel never needs it: cancelling
// only narrows, and it must work after the grant is gone). Relay checks it
// when it queues the job, and poll again when it would hand the job over, so
// a grant removed (or a mirror dropped) while the job waited in the queue
// stops the job on the hub.
func grantRefusal(rec AgentRecord, job Job) error {
	if job.IsHosts() && !HasCap(rec.Caps, CapHosts) {
		return ErrAgentNoHosts
	}
	if job.Op == OpInventory && !HasCap(rec.Caps, CapInventory) {
		return ErrAgentNoInventory
	}
	if job.IsDotfiles() && !HasCap(rec.Caps, CapDotfiles) {
		return ErrAgentNoDotfiles
	}
	if job.IsPackages() && job.Op != OpPackagesCancel && !HasCap(rec.Caps, CapPackages) {
		return ErrAgentNoPackages
	}
	if job.IsConfig() && !HasCap(rec.Caps, CapConfig) {
		return ErrAgentNoConfig
	}
	return nil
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
		reports:   map[string]*reportBudget{},
		caps:      map[string]*capsState{},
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
	// Package request reports (phase F): no cap check, see packagesReport.
	mux.HandleFunc("POST "+PathPackagesReport, h.withAgent(h.packagesReport))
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

// stillEnrolled re-checks the credential of an open long-poll and returns the
// agent's current record, whose grants may have changed since the poll was
// authenticated. When ok is false the request has been answered.
func (h *Hub) stillEnrolled(w http.ResponseWriter, cred, name string) (cur AgentRecord, ok bool) {
	cur, err := h.state.AuthenticateAgent(cred)
	switch {
	case err != nil && !errors.Is(err, ErrUnauthorized):
		h.authUnavailable(w, err)
	case err != nil || cur.Name != name:
		writeError(w, http.StatusUnauthorized, "unauthorized")
	default:
		return cur, true
	}
	return AgentRecord{}, false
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
			if _, ok := h.stillEnrolled(w, cred, a.Name); !ok {
				return
			}
			continue
		case pj := <-c.queue:
			if !h.stillPending(pj) {
				continue // the waiting parent gave up
			}
			// Re-check the credential: a revoke during the long-poll wins.
			cur, ok := h.stillEnrolled(w, cred, a.Name)
			if !ok {
				h.finish(pj, Result{Error: "agent not authorized (revoked, or the parent could not check it)"})
				return
			}
			// Re-check the grants on the current record: a grant removed
			// while the job waited in the queue (the panel's grant removal),
			// or a dotfiles mirror dropped meanwhile, refuses it here as
			// Relay would have, and the child, which keeps the grant in its
			// own binding, never sees it. A refused dotfiles job ends the
			// machine's job in hand when its relay returns the refusal.
			if err := grantRefusal(cur, pj.job); err != nil {
				h.refuseQueued(pj, err)
				continue // nothing was handed over: the poll stays open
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
		h.seq++
		pj.deliveredSeq = h.seq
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

// refuseQueued ends a job a poll took off the queue and may not hand over
// with the hub's own refusal err, which the relay returns as its error,
// unless someone claimed the job already. Like finish, it fires no event and
// logs nothing (nor does Relay when it refuses at queue time): nothing
// reached the child.
func (h *Hub) refuseQueued(pj *pendingJob, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] == pj {
		delete(h.jobs, pj.job.ID)
		pj.refused = err
		pj.deliver(Result{})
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
// mirror of the dotfiles allowance (unless the job was handed over before
// the machine last announced the allowance: dropLocalCapMirror), after h.mu
// is released (the state lock may wait) and before the relay gets the
// answer. On the answer to any other job a dotfiles block is dropped, and a
// packages block on the answer to any job that is not a packages job, so
// the hub passes on exactly what it accepted before phases E and F.
//
// The answer to a packages job is checked the same way (checkHubPackagesAnswer)
// and passed on with the hub's fixed text. One that fails is refused: the
// relay returns ErrPackagesInvalidAnswer. The checked answer then moves the
// hub's mirror (applyPackagesAnswer, outside h.mu, before the relay gets the
// answer): a request the machine took moves to planning, one it refused
// leaves the mirror, a cancel it answered unknown_request closes the record
// (not_at_machine); a not_granted answer to options or request drops the
// packages mirror under E's stamp rule. A packages answer fires no event.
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
	switch {
	case job.IsDotfiles():
		res, invalid = checkDotfilesAnswer(job, res)
	case job.IsPackages():
		res, invalid = checkHubPackagesAnswer(job, res)
		res.Config = nil
	case job.IsConfig():
		res, invalid = checkConfigAnswer(job, res)
	default:
		res.Dotfiles = nil
		res.Config = nil
	}
	if !job.IsPackages() {
		res.Packages = nil
	}
	res, badGroups := checkResultInventoryHosts(res)
	// A relayed inventory is neither hashed nor stored; the admin CLI gets
	// it with its config blocks checked (section 4.8).
	h.logInvalidConfig(a.Name, sanitizeInventoryConfig(res.Inventory, h.now()))
	h.mu.Lock()
	pj := h.takeLocked(id, a.Name)
	var deliveredSeq uint64
	if pj != nil {
		deliveredSeq = pj.deliveredSeq
		h.emitResultLocked(a.Name, pj.job, res)
		// The child reports its new state next (markDirtyAfter follows the
		// same rule): a stopped dotfiles run that changed entries earns the
		// upload, a pull that moved nothing does not.
		if resultChangedChild(pj.job, res) {
			h.creditUploadLocked(a.Name)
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
		var kind string
		switch {
		case pj.job.IsPackages():
			kind = "packages"
		case pj.job.IsConfig():
			kind = "config"
		default:
			kind = "dotfiles"
		}
		h.log.Printf("agent=%s op=%s answered with an invalid %s answer; refused: %v", a.Name, pj.job.Op, kind, invalid)
	}
	if dropped {
		h.log.Printf("agent=%s answered with secret references; dropped", a.Name)
	}
	switch {
	case pj.job.IsDotfiles() && res.Code == CodeNotGranted:
		h.dropLocalCapMirror(a, CapDotfiles, deliveredSeq)
	case pj.job.IsPackages() && res.Code == CodeNotGranted:
		h.dropLocalCapMirror(a, CapPackages, deliveredSeq)
	case pj.job.IsConfig() && res.Code == CodeNotGranted:
		h.dropLocalCapMirror(a, CapConfig, deliveredSeq)
	}
	if pj.job.IsPackages() {
		h.applyPackagesAnswer(a, pj.job, res, invalid != nil)
		if invalid != nil {
			// The relay reads it after it received from done (answer).
			pj.refused = ErrPackagesInvalidAnswer
		}
	}
	if badGroups {
		h.log.Printf("agent=%s answered with invalid hosts groups in the inventory; dropped", a.Name)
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

// dropLocalCapMirror removes the hub's mirror of the child-local allowance
// capName (CapDotfiles or CapPackages) of a, which answered not_granted to a
// job of that capability delivered at deliveredSeq: the person at the
// machine took it back (or never gave it to this enrollment). An answer to a
// job delivered before the machine last announced an allowance (the mirror's
// stamp, which every allow announcement sets) is older than that allowance,
// which the child may be recording right now; it keeps the mirror, or the
// child's next reconcile would remove the fresh allowance. The drop holds the
// machine's capsState.mu against a concurrent announcement. Never called
// under h.mu.
func (h *Hub) dropLocalCapMirror(a AgentRecord, capName string, deliveredSeq uint64) {
	cs := h.capsStateOf(a.Name)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	h.mu.Lock()
	stamp := cs.stamp
	h.mu.Unlock()
	if deliveredSeq < stamp {
		h.log.Printf("agent=%s answered not_granted to a job it was handed before it allowed %s again: the %s mirror is kept", a.Name, capName, capName)
		return
	}
	if err := h.state.SetLocalCap(a, capName, false); err != nil {
		h.log.Printf("agent=%s answered not_granted, but the %s mirror could not be dropped: %v", a.Name, capName, err)
		return
	}
	h.log.Printf("agent=%s answered not_granted: the %s mirror is dropped", a.Name, capName)
}

// logResult logs one answered job: names and flags only, never a value. A
// dotfiles line holds what the hub checked: the code, the plan id's first 12
// hex digits, the mode and counts, never an entry, a path or child text. A
// packages line holds the checked code and state, the request id's first 8
// hex digits and counts, never a group or package name or child text
// (packagesLogSummary).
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
	case job.IsPackages():
		h.log.Printf("agent=%s op=%s %s", agent, job.Op, packagesLogSummary(job, res))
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

// Announcements that change a machine's mirror are limited per machine: each
// one takes the state lock, rewrites agents.json (which every child request
// reads again) and writes a log line, so an enrolled child, broken or
// compromised, must not be able to toggle its allowance in a loop and starve
// what waits for that lock (the inventory upload budget's reason). An
// announcement that changes nothing takes none of these and is not limited;
// a person runs `envmgr agent allow|deny` by hand, far below the budget.
const (
	// capsChangeBurst is how many changing announcements a machine may send
	// at once.
	capsChangeBurst = 4
	// capsChangeEvery is how often a machine earns one more, up to the burst.
	capsChangeEvery = 15 * time.Second
)

// capsState is the hub's in-memory bookkeeping of one machine's mirror of
// its child-local allowances (dotfiles and packages).
type capsState struct {
	// mu orders the changes to the machine's mirror: an announcement
	// (agentCaps) and the drop on a not_granted answer (dropLocalCapMirror)
	// each hold it from their read to their write, so neither acts on what
	// the other is about to change. It is taken before the state lock and
	// never under h.mu.
	mu sync.Mutex

	// The fields below are guarded by Hub.mu.

	// stamp is Hub.seq when an announcement last allowed a capability,
	// either one (0: none since the hub started or the name was enrolled
	// again). One stamp serves both: an allow of the other capability only
	// keeps a mirror that a not_granted answer might have dropped.
	stamp uint64
	// tokens and at are the budget of changing announcements, a token bucket
	// like the inventory upload budget: capsChangeBurst at first, one more
	// every capsChangeEvery up to the burst.
	tokens float64
	at     time.Time
}

// capsStateOf returns name's bookkeeping, made on first use. forgetMachine
// and machineLeft drop it; whoever still holds the old one only reaches
// SetLocalCap, which checks the enrollment again.
func (h *Hub) capsStateOf(name string) *capsState {
	h.mu.Lock()
	defer h.mu.Unlock()
	cs := h.caps[name]
	if cs == nil {
		cs = &capsState{tokens: capsChangeBurst, at: h.now()}
		h.caps[name] = cs
	}
	return cs
}

// takeCapsChangeLocked spends one changing announcement of cs's budget. It
// returns 0 when the change may go ahead, otherwise how long until the next
// one may.
func (h *Hub) takeCapsChangeLocked(cs *capsState) time.Duration {
	now := h.now()
	if elapsed := now.Sub(cs.at); elapsed > 0 && cs.tokens < capsChangeBurst {
		cs.tokens = min(capsChangeBurst, cs.tokens+float64(elapsed)/float64(capsChangeEvery))
	}
	cs.at = now
	if cs.tokens >= 1 {
		cs.tokens--
		return 0
	}
	return time.Duration((1 - cs.tokens) * float64(capsChangeEvery))
}

// agentCaps records a child's announcement of a child-local allowance
// (`envmgr agent allow|deny dotfiles|packages`) in the hub's mirror
// (SetLocalCap). It accepts only LocalCaps: a child can never add an invite
// grant this way, and nothing else (web, admin loopback, token) can add a cap
// at all. It emits no webhook.
//
// Holding the machine's capsState.mu, it reads agents.json again without the
// state lock. A machine revoked or enrolled again under its name since the
// request was authenticated gets 401. An announcement that changes nothing
// is answered 204 from that read: no state lock, no write, no log line. A
// change spends one of the machine's budget (429 with Retry-After beyond
// it, nothing changed) and is written under the state lock, which checks the
// enrollment again (401). An allow, changed or not, stamps the mirror before
// the 204, so a not_granted answer to a job handed over before it cannot
// drop it (dropLocalCapMirror). When agents.json cannot be read or the
// change cannot be recorded, the answer is 503 with Retry-After: never 401,
// which a child takes as a revocation.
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
		writeError(w, http.StatusBadRequest, "only a capability the child allows itself (dotfiles, packages or config) can be set here")
		return
	}
	allowed := *req.Allowed
	cs := h.capsStateOf(a.Name)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	agents, err := h.state.readAgents()
	if err != nil {
		h.capsUnavailable(w, a.Name, req.Cap, err)
		return
	}
	cur, ok := sameEnrollment(agents, a)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if HasCap(cur.Caps, req.Cap) != allowed {
		h.mu.Lock()
		wait := h.takeCapsChangeLocked(cs)
		h.mu.Unlock()
		if wait > 0 {
			w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
			writeError(w, http.StatusTooManyRequests, "too many capability changes, try again later")
			return
		}
		err := h.state.SetLocalCap(a, req.Cap, allowed)
		switch {
		case errors.Is(err, ErrUnauthorized):
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		case err != nil:
			h.capsUnavailable(w, a.Name, req.Cap, err)
			return
		}
		verb := "allowed"
		if !allowed {
			verb = "took back"
		}
		h.log.Printf("agent=%s %s %s on the machine", a.Name, verb, req.Cap)
	}
	if allowed {
		h.mu.Lock()
		h.seq++
		cs.stamp = h.seq
		h.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

// capsUnavailable answers an announcement whose change could not be read or
// recorded (agents.json unreadable, the state lock held too long): 503 with
// Retry-After. Nothing changed, and the child's command says so.
func (h *Hub) capsUnavailable(w http.ResponseWriter, name, capName string, err error) {
	h.log.Printf("agent=%s cap %s: could not record the change: %v", name, capName, err)
	w.Header().Set("Retry-After", fmt.Sprint(int(lockWait.Seconds())))
	writeError(w, http.StatusServiceUnavailable, "the parent cannot record the change right now; try again later")
}

func (h *Hub) leave(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	err := h.state.Revoke(a.Name)
	switch {
	case errors.Is(err, ErrCleanupIncomplete):
		// The agent is gone; only its tags, inventory or package requests stayed behind.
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
	// The hosts groups are untrusted: an upload whose groups break the
	// hostspec rules or the bounds is refused whole (400), like a body that
	// does not decode. Groups from a machine without the hosts grant are
	// dropped, not refused: the rest of its inventory is still good.
	if err := checkInventoryHosts(inv.Hosts); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !HasCap(a.Caps, CapHosts) {
		inv, _ = withoutHostsGroups(inv)
	}
	// A config block that breaks the rules is dropped and its profile
	// marked configInvalid; the upload itself is still taken (section 4.8).
	h.logInvalidConfig(a.Name, sanitizeInventoryConfig(&inv, h.now()))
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
// ends before anything reached the child (offline, busy, a grant removed
// while the job waited in the queue, or a caller that stopped waiting before
// a poll took the job) fires no event. A job whose grant was removed (or, for
// a dotfiles job, whose mirror of the child's allowance was dropped) while it
// waited gets the refusal of a job relayed after the removal (grantRefusal),
// never ErrNotDelivered or a timeout. A job that may change the child
// (changesChild) and that the child was handed is accounted for whether or
// not the caller still waits: the child's answer fires its events (result),
// and when none comes within its timeout, operation.failed says so
// (timedOut; callerGone for a caller that left, drainDotfiles for a dotfiles
// job).
//
// A machine takes one dotfiles job at a time (decision 18): while one is in
// hand, every other relay to the machine, dotfiles or not, gets
// ErrDotfilesBusy at once and nothing is queued, rather than waiting behind
// it, timing out at the hub and running on the child later. A full queue
// gets ErrAgentBusy. A dotfiles or packages job has two timers
// (twoPhaseRelay, awaitDotfiles): at most dotfilesQueueWait in the queue
// (ErrNotDelivered after it: nothing ran), then its run timeout from
// delivery. Every other job waits RelayTimeout from enqueue. A packages job
// never becomes the job in hand (it is short).
//
// Package jobs (phase F): packages.options and packages.cancel are relayed
// here; their answers are checked (checkHubPackagesAnswer) and an invalid one
// returns ErrPackagesInvalidAnswer. packages.request is refused here
// (errPackagesRequestRelay): it is sent only by SendPackagesRequest and
// SendPackagesDraft, which keep the hub's mirror (one open request per
// machine, the daily rate, the record the machine's reports complete).
func (h *Hub) Relay(ctx context.Context, agent string, job Job) (Result, error) {
	if job.Op == OpPackagesRequest {
		return Result{}, errPackagesRequestRelay
	}
	res, _, err := h.relayJob(ctx, agent, job)
	return res, err
}

// relayJob is Relay without its packages.request refusal. It also returns
// the pending job, nil when the relay ended before admit queued it, so a
// packages request can tell whether a poll handed it to the child
// (packagesDelivered).
func (h *Hub) relayJob(ctx context.Context, agent string, job Job) (Result, *pendingJob, error) {
	if err := job.Validate(); err != nil {
		return Result{}, nil, err
	}
	rec, err := h.state.Agent(agent)
	if err != nil {
		return Result{}, nil, err
	}
	if err := grantRefusal(rec, job); err != nil {
		return Result{}, nil, err
	}
	if job.Mutates() && rec.Role != RoleReadWrite {
		return Result{}, nil, ErrAgentReadOnly
	}
	job.ID = randomID(16)
	pj := &pendingJob{job: job, agent: rec.Name, done: make(chan Result, 1)}
	if job.twoPhaseRelay() {
		pj.deliveredCh = make(chan struct{})
	}
	c, err := h.admit(pj)
	if err != nil {
		return Result{}, nil, err
	}
	if job.twoPhaseRelay() {
		res, err := h.awaitDotfiles(ctx, c, pj)
		return res, pj, err
	}
	// No deferred abandon: a job the child was handed may outlive a caller
	// that leaves (callerGone); every other end claims it (result, timedOut).
	timeout := h.relayTimeoutFor(job)
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-pj.done:
		res, err := pj.answer(res, nil)
		res, err = h.relayedHostsGroups(rec.Name, res, err)
		return res, pj, err
	case <-timer.C:
		// An answer or a refusal that claimed the job at the last moment
		// comes back through timedOut.
		res, err := pj.answer(h.timedOut(pj))
		res, err = h.relayedHostsGroups(rec.Name, res, err)
		return res, pj, err
	case <-ctx.Done():
		h.callerGone(pj, time.Until(deadline))
		return Result{}, pj, ctx.Err()
	}
}

// packagesDelivered reports whether a poll handed pj to the child.
func (h *Hub) packagesDelivered(pj *pendingJob) bool {
	if pj == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return pj.delivered
}

// admit queues pj for its machine, all under h.mu: ErrDotfilesBusy while the
// machine has a dotfiles job in hand, ErrAgentOffline when it is not
// connected, ErrAgentBusy when its queue is full. A dotfiles job becomes the
// machine's job in hand (endDotfilesJob ends it).
func (h *Hub) admit(pj *pendingJob) (*agentConn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.conns[pj.agent]; c != nil && c.dotfilesJob != "" {
		return nil, ErrDotfilesBusy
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
		// An answer that claimed the job at the last moment comes back
		// through timedOut.
		return pj.answer(h.timedOut(pj))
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

// dotfilesAnswered returns the answer to a dotfiles job. The hub's own
// refusal of a job a poll took off the queue (refuseQueued: a grant or the
// dotfiles mirror gone while it waited) is returned as itself (answer). Any
// other answer to a job that was never delivered can only come from a poll
// that refused the child before handing it over (finish): nothing ran, so it
// is ErrNotDelivered.
func (h *Hub) dotfilesAnswered(pj *pendingJob, res Result) (Result, error) {
	if pj.refused != nil {
		return pj.answer(res, nil)
	}
	h.mu.Lock()
	delivered := pj.delivered
	h.mu.Unlock()
	if !delivered {
		return Result{}, ErrNotDelivered
	}
	return pj.answer(res, nil)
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

// relayedHostsGroups keeps the hosts groups of a relayed inventory answer to
// the hosts grant: the record is read again when the answer arrives, and the
// groups are removed when it lacks CapHosts (or the machine is gone). A
// grant removal changes only the hub's record, so the child may still send
// them; the hub never shows them to anyone then. The answer was checked when
// it arrived (result, checkResultInventoryHosts).
func (h *Hub) relayedHostsGroups(agent string, res Result, err error) (Result, error) {
	if err != nil || res.Inventory == nil {
		return res, err
	}
	if rec, rerr := h.state.Agent(agent); rerr == nil && HasCap(rec.Caps, CapHosts) {
		return res, nil
	}
	inv, _ := withoutHostsGroups(*res.Inventory)
	res.Inventory = &inv
	return res, nil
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
		if req.Job.IsConfig() {
			// Phase G decision G3-8: attach is TOTP-gated in the panel; the
			// loopback relay takes no config op at all.
			writeError(w, http.StatusBadRequest, "config-server sources are only available from the panel")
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
