package remote

import (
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
// characters (terminal escapes, bidi overrides) and invalid UTF-8 become
// spaces, and the result is cut on a character boundary to at most limit
// bytes, so a child cannot move a terminal cursor, hide text or grow a log
// or a webhook payload without bound.
func cleanText(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), limit))
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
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
// whether a run DID change the child is resultChangedChild.
func (j Job) changesChild() bool {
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
// after releasing h.mu (timedOut waits for it).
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
// changed something (resultChangedChild: a pull that moved HEAD, a real link
// or unlink with a change op, a stopped one included); a status, a plan, a
// dry run or a no-op pull fire nothing (decision 25). No dotfiles answer can
// reach profile.changed or hosts.changed.
func (h *Hub) emitResultLocked(machine string, job Job, res Result) {
	if job.IsDotfiles() {
		if !res.OK {
			h.emitFailedLocked(machine, job, cleanText(DotfilesErrorText(res.Code), maxEventErrorBytes))
		}
		if resultChangedChild(job, res) {
			h.emit("dotfiles.changed", map[string]string{"machine": machine, "op": job.Op})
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

// abandon drops pj from the pending set when nobody claimed it yet. It is the
// claim of a relay that stops waiting (busy queue, cancelled caller); it
// fires no event.
func (h *Hub) abandon(pj *pendingJob) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs[pj.job.ID] == pj {
		delete(h.jobs, pj.job.ID)
	}
}

// timedOut ends a relay whose child gave no answer within its timeout
// (RelayTimeout, or a dotfiles job's run timeout from delivery). An answer
// that claimed the job at the last moment is used: only result and finish
// claim a job besides the relay itself, and both deliver right away (result
// after the mirror drop, bounded by the state lock's wait), so the wait is
// short. Otherwise the relay claims the job itself, so a late answer is
// refused (404) and fires nothing. A job that may change the child
// (changesChild) and that the child was handed may or may not have been
// applied, and operation.failed says so; a job that never left the hub, a
// read, a plan or a dry run reports nothing.
func (h *Hub) timedOut(pj *pendingJob) (Result, error) {
	h.mu.Lock()
	if h.jobs[pj.job.ID] != pj {
		h.mu.Unlock()
		return <-pj.done, nil
	}
	delete(h.jobs, pj.job.ID)
	unanswered := pj.delivered && pj.job.changesChild()
	if unanswered {
		h.emitFailedLocked(pj.agent, pj.job, errNoAnswer)
	}
	h.mu.Unlock()
	if unanswered {
		h.log.Printf("agent=%s op=%s profile=%q: %s", pj.agent, pj.job.Op, pj.job.Args.Profile, errNoAnswer)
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
// unless it was cancelled or the machine was forgotten meanwhile.
func (h *Hub) inventoryTrailing(name string, ev *inventoryEvents, gen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.invEvents[name] != ev || ev.gen != gen || ev.trailing == nil {
		return
	}
	ev.trailing = nil
	ev.last = h.now()
	h.emit("machine.inventory_changed", map[string]string{"machine": name})
}
