package remote

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Webhook events of relayed jobs and inventory uploads (phase D, decisions
// D15 and D17). Fields carry ids and NAMES only, never a value, a secret
// reference or a hash. Only these keys are ever set: machine, profile,
// variable, op, error.

const (
	// maxResultErrorBytes caps a child's error text before the hub passes it
	// to the relay's caller (CLI, panel, audit).
	maxResultErrorBytes = 1024
	// maxEventErrorBytes caps the error field of operation.failed (D15).
	maxEventErrorBytes = 256
	// maxResultCodeBytes caps a child's result code (codes are short words).
	maxResultCodeBytes = 64
	// inventoryEventEvery is the shortest gap between two
	// machine.inventory_changed events of one machine (D17).
	inventoryEventEvery = 60 * time.Second
	// errNoAnswer is the operation.failed error of a write the child was
	// handed but did not answer before the relay timeout.
	errNoAnswer = "no answer before the timeout"
)

// cleanText makes untrusted text safe to show and store: control and format
// characters (terminal escapes, bidi overrides), the line and paragraph
// separators U+2028 and U+2029 (line breaks to some log viewers and
// terminals) and invalid UTF-8 become spaces, and the result is cut on a
// character boundary to at most limit bytes, so a child cannot move a
// terminal cursor, hide text, split a log or audit line or grow a log or a
// webhook payload without bound.
func cleanText(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), limit))
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			r = ' '
		}
		if b.Len()+utf8.RuneLen(r) > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// cleanChildResult prepares a child's answer for the relay's caller. The
// child is untrusted: a profile with secret references is dropped, an older
// child's unknown-operation error becomes a structured code, and the free
// text it chose (error, code) loses control characters and is capped. The
// value of a reveal is passed on untouched and never logged.
func cleanChildResult(res Result) Result {
	if res.Profile != nil && res.Profile.HasSecrets() {
		res = Result{Code: CodeSecretProfile, Error: ErrChildSecrets.Error()}
	}
	// Normalize unknown-operation errors from older children so the parent
	// CLI sees a structured code instead of parsing free text.
	if !res.OK && res.Code == "" && strings.Contains(res.Error, "unknown operation") {
		res = Result{OK: false, Code: CodeUnknownOperation, Error: "this agent runs an older envmgr version that does not support this operation; update envmgr on that machine"}
	}
	res.Error = cleanText(res.Error, maxResultErrorBytes)
	res.Code = cleanText(res.Code, maxResultCodeBytes)
	return res
}

// changesChild reports whether j may change the child: a mutating job,
// except those that write nothing: dotfiles.plan and every dry run (hosts or
// dotfiles.unlink). dotfiles.status is not mutating. (Profile jobs have no dry
// run: the child ignores the flag there and applies them.) For a dotfiles job
// whether a run DID change the child is resultChangedChild. A packages job
// never counts, packages.request included: it changes only the child's
// request store, nothing is installed without a person at the machine, and
// its events come from the child's reports (phase F), never from the relay.
func (j Job) changesChild() bool {
	if j.IsPackages() {
		return false
	}
	if !j.Mutates() || j.Op == OpDotfilesPlan {
		return false
	}
	return !(j.Args.DryRun && (j.IsHosts() || j.Op == OpDotfilesUnlink))
}

// takeLocked claims job id for its own agent: it leaves the pending set at
// once. It returns nil when the job is unknown, belongs to another agent, or
// was already claimed (answered, refused or given up), so every job is
// answered at most once and only one answer fires events. The caller holds
// h.mu, and must deliver an answer to the job it took, at the latest right
// after releasing h.mu (timedOut waits for it). A write whose caller stopped
// waiting is still pending until its window ends (callerGone), so its answer
// is taken here as usual; nobody reads that delivery.
func (h *Hub) takeLocked(id, agent string) *pendingJob {
	pj := h.jobs[id]
	if pj == nil || pj.agent != agent {
		return nil // a child can only answer its own jobs
	}
	delete(h.jobs, id)
	return pj
}

// deliver hands res to the relay waiting for pj. done is buffered (1) and the
// claim makes this its only send, so it never blocks.
func (pj *pendingJob) deliver(res Result) {
	select {
	case pj.done <- res:
	default:
	}
}

// emitResultLocked fires the webhook events of one claimed answer:
// operation.failed for a failed job (reads included), profile.changed or
// hosts.changed for an applied write. profile.changed names the variable of a
// set or unset; the name comes from the job (validated), never from the
// child. The caller holds h.mu and delivers the answer afterwards, so a relay
// that returns the answer finds its events already emitted.
//
// A dotfiles answer, already checked (checkDotfilesAnswer), fires
// operation.failed {machine, op, error} with the hub's fixed text for its
// code when it failed, and dotfiles.changed {machine, op} only when it
// changed something (resultChangedChild: a pull that moved HEAD, a stopped
// pull whose state after git could not be read, a real link or unlink with a
// change op, a stopped one included); a status, a plan, a dry run or a no-op
// pull fire nothing (decision 25). No dotfiles answer can reach
// profile.changed or hosts.changed.
//
// A packages answer fires nothing, a refusal included: the packages.* events
// come only from the child's reports (phase F, section 9), never from a
// relay answer, and a failed relay is the caller's answer alone.
func (h *Hub) emitResultLocked(machine string, job Job, res Result) {
	if job.IsPackages() {
		return
	}
	if job.IsDotfiles() {
		if !res.OK {
			h.emitFailedLocked(machine, job, cleanText(DotfilesErrorText(res.Code), maxEventErrorBytes))
		}
		if resultChangedChild(job, res) {
			h.emit("dotfiles.changed", map[string]string{"machine": machine, "op": job.Op})
		}
		return
	}
	if job.IsConfig() {
		// res.Error is always a hub text here: checkConfigAnswer replaced the
		// child's with ConfigErrorText (or "profile not found").
		if !res.OK {
			h.emitFailedLocked(machine, job, cleanText(res.Error, maxEventErrorBytes))
		} else if res.Config != nil && res.Config.Changed {
			fields := jobFields(machine, job)
			fields["op"] = job.Op
			h.emit("profile.changed", fields)
		}
		return
	}
	if !res.OK {
		h.emitFailedLocked(machine, job, cleanText(res.Error, maxEventErrorBytes))
		return
	}
	if !job.changesChild() {
		return
	}
	fields := jobFields(machine, job)
	switch {
	case job.Op == OpSet, job.Op == OpUnset:
		fields["variable"] = job.Args.Var
		h.emit("profile.changed", fields)
	case job.Op == OpPut, job.Op == OpDelete:
		h.emit("profile.changed", fields)
	case job.IsHosts():
		h.emit("hosts.changed", fields)
	}
}

// emitFailedLocked fires operation.failed for job on machine: machine, op,
// profile and errText, which the caller has already cleaned and capped.
func (h *Hub) emitFailedLocked(machine string, job Job, errText string) {
	fields := jobFields(machine, job)
	fields["op"] = job.Op
	if errText != "" {
		fields["error"] = errText
	}
	h.emit("operation.failed", fields)
}

// jobFields returns the event fields naming the machine and, when the job has
// one, the profile. Empty fields are left out (the payload omits them too).
func jobFields(machine string, job Job) map[string]string {
	fields := map[string]string{"machine": machine}
	if job.Args.Profile != "" {
		fields["profile"] = job.Args.Profile
	}
	return fields
}

// abandon drops pj from the pending set when nobody claimed it yet; it fires
// no event. A dotfiles relay calls it when it ends (awaitDotfiles), where it
// is a no-op once the job was claimed. (A busy machine never gets a job
// registered: admit refuses it first.)
func (h *Hub) abandon(pj *pendingJob) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] == pj {
		delete(h.jobs, pj.job.ID)
	}
}

// callerGone ends the wait of a relay whose caller stopped waiting (an
// aborted request), left before its RelayTimeout would have ended. It is for
// the jobs other than dotfiles ones (awaitDotfiles has drainDotfiles). A job
// no poll has taken yet is dropped: it never reaches the child. So is a job
// that changes nothing (a read, a hosts dry run): its late answer is refused
// (404) and reports nothing. A job that may change the child (changesChild)
// and that the child was handed may still be applied, so it stays pending
// for the rest of the window: the child's answer fires its events as if the
// caller still waited, and when none comes, writeUnanswered reports it like
// a timeout.
func (h *Hub) callerGone(pj *pendingJob, left time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] != pj {
		return // answered meanwhile: its events are out
	}
	if !pj.delivered || !pj.job.changesChild() || h.stopped {
		delete(h.jobs, pj.job.ID)
		return
	}
	h.cfg.afterFunc(left, func() { h.writeUnanswered(pj) })
}

// writeUnanswered closes the window of a write whose caller stopped waiting:
// unless the child answered meanwhile, the job is dropped and
// operation.failed says that no answer came, as timedOut does for a caller
// that waited. A stopped hub drops it silently.
func (h *Hub) writeUnanswered(pj *pendingJob) {
	h.mu.Lock()
	if h.jobs[pj.job.ID] != pj {
		h.mu.Unlock()
		return
	}
	delete(h.jobs, pj.job.ID)
	report := !h.stopped
	if report {
		h.emitFailedLocked(pj.agent, pj.job, errNoAnswer)
	}
	h.mu.Unlock()
	if report {
		h.log.Printf("agent=%s op=%s profile=%q: %s", pj.agent, pj.job.Op, pj.job.Args.Profile, errNoAnswer)
	}
}

// timedOut ends a relay whose child gave no answer within its timeout
// (RelayTimeout, or a dotfiles job's run timeout from delivery). An answer
// that claimed the job at the last moment is used: only result, finish and
// refuseQueued claim a job besides the relay itself. finish and
// refuseQueued deliver under h.mu, at once. result delivers at once too,
// except for a not_granted answer to a dotfiles job, which first drops the
// mirror (dropDotfilesMirror): that waits for the machine's capsState.mu
// and then for the state lock. Each holder of capsState.mu (an
// announcement, another drop) waits at most lockWait for the state lock,
// and the caps budget (capsChangeBurst) bounds how many changing
// announcements can queue ahead. An announcement that changes nothing, or
// one the spent budget refuses, holds capsState.mu only for one read of
// agents.json, never for the state lock. So the wait is bounded, and long
// only while another process holds the state lock. The relay passes the
// answer through pendingJob.answer, so a refusal stays a refusal. Otherwise
// the relay claims the job itself, so a late answer is refused (404) and
// fires nothing. A job that may change the child (changesChild) and that
// the child was handed may or may not have been applied: operation.failed
// says so, unless the hub has stopped, and the error is ErrRelayNoAnswer
// (stopped hub included). A job that never left the hub, a read, a plan or
// a dry run that changes nothing reports nothing and returns
// ErrRelayTimeout. A packages job is claimed the same way and reports
// nothing at all, no event and no log line, and returns ErrRelayTimeout:
// whatever the child did reaches the hub as a report (phase F).
func (h *Hub) timedOut(pj *pendingJob) (Result, error) {
	h.mu.Lock()
	if h.jobs[pj.job.ID] != pj {
		h.mu.Unlock()
		return <-pj.done, nil
	}
	delete(h.jobs, pj.job.ID)
	if pj.job.IsPackages() {
		h.mu.Unlock()
		return Result{}, ErrRelayTimeout
	}
	// A stopped hub reports nothing, as writeUnanswered does: panel relays
	// run on context.Background() and can time out after Close.
	unanswered := pj.delivered && pj.job.changesChild() && !h.stopped
	if unanswered {
		h.emitFailedLocked(pj.agent, pj.job, errNoAnswer)
	}
	// Same rule as unanswered, without the stopped check: the caller is
	// told the change may have landed even when the hub stops.
	mayHaveLanded := pj.delivered && pj.job.changesChild()
	h.mu.Unlock()
	if unanswered {
		h.log.Printf("agent=%s op=%s profile=%q: %s", pj.agent, pj.job.Op, pj.job.Args.Profile, errNoAnswer)
	}
	if mayHaveLanded {
		return Result{}, ErrRelayNoAnswer
	}
	return Result{}, ErrRelayTimeout
}

// inventoryEvents throttles machine.inventory_changed for one machine (D17):
// at most one event per inventoryEventEvery; a change inside the window
// schedules one trailing event at its end, which covers every change made
// until then.
type inventoryEvents struct {
	last     time.Time // when the last event was emitted
	trailing hubTimer  // the scheduled trailing event, nil when none
	gen      uint64    // identifies the scheduled trailing event
}

// cancel drops the scheduled trailing event, if any.
func (e *inventoryEvents) cancel() {
	e.gen++
	if e.trailing != nil {
		e.trailing.Stop()
		e.trailing = nil
	}
}

// inventoryChanged emits machine.inventory_changed for name now, or schedules
// the one trailing event when the last event is too recent.
func (h *Hub) inventoryChanged(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	ev := h.invEvents[name]
	if ev == nil {
		ev = &inventoryEvents{}
		h.invEvents[name] = ev
	}
	if ev.trailing != nil {
		return // the trailing event already covers this change
	}
	now := h.now()
	every := h.cfg.inventoryEventEvery
	if ev.last.IsZero() || now.Sub(ev.last) >= every {
		ev.last = now
		h.emit("machine.inventory_changed", map[string]string{"machine": name})
		return
	}
	ev.gen++
	gen := ev.gen
	ev.trailing = h.cfg.afterFunc(ev.last.Add(every).Sub(now), func() { h.inventoryTrailing(name, ev, gen) })
}

// inventoryTrailing emits the trailing event scheduled by inventoryChanged,
// unless it was cancelled, the machine was forgotten or left meanwhile, or
// the machine no longer reports its inventory: it was revoked, or its
// inventory grant was removed (which also drops the stored inventory). A
// revoke made by the parent CLI and a grant removal made by the panel both
// reach the hub only through the state files, so they are read here, before
// h.mu is taken (a file read does not belong under it). When the state
// cannot be read, the event goes out: the change was made while the machine
// was enrolled with the grant.
func (h *Hub) inventoryTrailing(name string, ev *inventoryEvents, gen uint64) {
	reports := h.reportsInventory(name)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.invEvents[name] != ev || ev.gen != gen || ev.trailing == nil {
		return
	}
	ev.trailing = nil
	if !reports {
		delete(h.invEvents, name)
		return
	}
	ev.last = h.now()
	h.emit("machine.inventory_changed", map[string]string{"machine": name})
}

// reportsInventory reports whether the state files say that name still
// reports its inventory: it is enrolled and its record holds the inventory
// grant. A state that cannot be read counts as yes.
func (h *Hub) reportsInventory(name string) bool {
	rec, err := h.state.Agent(name)
	if err != nil {
		return !errors.Is(err, ErrAgentNotFound)
	}
	return HasCap(rec.Caps, CapInventory)
}
