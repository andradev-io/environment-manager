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

	"github.com/andradev-io/environment-manager/internal/webhooks"
)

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
)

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
}

type pendingJob struct {
	job   Job
	agent string
	done  chan Result
	// delivered is set under Hub.mu when a poll hands the job to the child:
	// from then on the child may have acted on it.
	delivered bool
	// refused is the hub's own refusal of a job a poll took off the queue
	// and did not hand over (refuseQueued); the relay returns it as its
	// error. It is set under Hub.mu before the job's only send on done, so
	// the relay reads it after it received from done (answer).
	refused error
}

// answer is the relay's return for the answer res (and err, from timedOut)
// of pj: the hub's own refusal when a poll refused the job, else res and err.
func (pj *pendingJob) answer(res Result, err error) (Result, error) {
	if err == nil && pj.refused != nil {
		return Result{}, pj.refused
	}
	return res, err
}

// grantRefusal returns the hub's refusal of job for the agent whose current
// record is rec, or nil: a hosts job needs CapHosts, the inventory operation
// CapInventory. Relay checks it when it queues the job, and poll again when
// it would hand the job over, so a grant removed while the job waited in the
// queue stops the job on the hub.
func grantRefusal(rec AgentRecord, job Job) error {
	if job.IsHosts() && !HasCap(rec.Caps, CapHosts) {
		return ErrAgentNoHosts
	}
	if job.Op == OpInventory && !HasCap(rec.Caps, CapInventory) {
		return ErrAgentNoInventory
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
			// while the job waited in the queue (the panel's grant removal)
			// refuses it here as Relay would have, and the child, which
			// keeps the grant in its own binding, never sees it.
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
// was claimed meanwhile.
func (h *Hub) markDelivered(pj *pendingJob) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] != pj {
		return false
	}
	pj.delivered = true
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
func (h *Hub) result(w http.ResponseWriter, r *http.Request, a AgentRecord) {
	id := r.PathValue("id")
	var res Result
	if !decodeBody(w, r, &res) {
		return
	}
	dropped := res.Profile != nil && res.Profile.HasSecrets()
	res = cleanChildResult(res)
	res, badGroups := checkResultInventoryHosts(res)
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
		writeError(w, http.StatusNotFound, "unknown job")
		return
	}
	h.logResult(a.Name, pj.job, res.OK)
	if dropped {
		h.log.Printf("agent=%s answered with secret references; dropped", a.Name)
	}
	if badGroups {
		h.log.Printf("agent=%s answered with invalid hosts groups in the inventory; dropped", a.Name)
	}
	pj.deliver(res)
	w.WriteHeader(http.StatusNoContent)
}

// logResult logs one answered job: names and flags only, never a value.
func (h *Hub) logResult(agent string, job Job, ok bool) {
	switch {
	case job.Op == OpReveal:
		// Never log the revealed value; log only metadata.
		h.log.Printf("agent=%s op=reveal profile=%q variable=%q ok=%v", agent, job.Args.Profile, job.Args.Var, ok)
	case job.IsHosts():
		h.log.Printf("agent=%s op=%s profile=%q group=%q hostnames=%v dryRun=%v ok=%v", agent, job.Op, job.Args.Profile, job.Args.Group, job.Args.Hostnames, job.Args.DryRun, ok)
	default:
		h.log.Printf("agent=%s op=%s profile=%q ok=%v", agent, job.Op, job.Args.Profile, ok)
	}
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

func (h *Hub) onlineLocked(name string) bool {
	c := h.conns[name]
	return c != nil && (c.polling > 0 || h.now().Sub(c.lastPoll) < h.cfg.OfflineAfter)
}

// Relay sends job to the named agent and waits for its answer. A relay that
// ends before anything reached the child (offline, busy, a grant removed
// while the job waited in the queue, or a caller that stopped waiting before
// a poll took the job) fires no event. A job whose grant was removed while it
// waited gets the refusal of a job relayed after the removal (grantRefusal).
// A mutating job the child was handed is accounted for whether or not the
// caller still waits: the child's answer fires its events (result), and when
// none comes within RelayTimeout, operation.failed says so (timedOut,
// callerGone).
func (h *Hub) Relay(ctx context.Context, agent string, job Job) (Result, error) {
	if err := job.Validate(); err != nil {
		return Result{}, err
	}
	rec, err := h.state.Agent(agent)
	if err != nil {
		return Result{}, err
	}
	if err := grantRefusal(rec, job); err != nil {
		return Result{}, err
	}
	if job.Mutates() && rec.Role != RoleReadWrite {
		return Result{}, ErrAgentReadOnly
	}
	job.ID = randomID(16)
	pj := &pendingJob{job: job, agent: rec.Name, done: make(chan Result, 1)}
	h.mu.Lock()
	if !h.onlineLocked(rec.Name) {
		h.mu.Unlock()
		return Result{}, ErrAgentOffline
	}
	c := h.conn(rec.Name)
	h.jobs[job.ID] = pj
	h.mu.Unlock()
	select {
	case c.queue <- pj:
	default:
		h.abandon(pj)
		return Result{}, errors.New("agent is busy, try again")
	}
	deadline := time.Now().Add(h.cfg.RelayTimeout)
	timer := time.NewTimer(h.cfg.RelayTimeout)
	defer timer.Stop()
	select {
	case res := <-pj.done:
		res, err := pj.answer(res, nil)
		return h.relayedHostsGroups(rec.Name, res, err)
	case <-timer.C:
		// An answer or a refusal that claimed the job at the last moment
		// comes back through timedOut.
		res, err := pj.answer(h.timedOut(pj))
		return h.relayedHostsGroups(rec.Name, res, err)
	case <-ctx.Done():
		h.callerGone(pj, time.Until(deadline))
		return Result{}, ctx.Err()
	}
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
		res, err := h.Relay(r.Context(), req.Agent, req.Job)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, res)
		case errors.Is(err, ErrAgentNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, ErrAgentOffline):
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
