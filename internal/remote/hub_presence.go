package remote

import "time"

// Machine presence for the machine.online / machine.offline webhook events
// (phase D, decision D16). The hub keeps one small state machine per machine
// name and emits exactly one event per transition:
//
//	unknown or offline --poll starts--> online             machine.online
//	online --grace window ends with no poll--> offline     machine.offline
//
// Every machine is unknown when the hub starts. The grace window is
// HubConfig.OfflineAfter, the same window onlineLocked uses for relays. A
// machine that polls again inside the window never goes offline: the poll
// cancels the pending check. There is at most one pending check per machine,
// and a stopped hub arms none.

// hubTimer is the part of *time.Timer the hub needs, so tests can run the
// offline checks and the trailing inventory events by hand.
type hubTimer interface {
	Stop() bool
}

func realAfterFunc(d time.Duration, f func()) hubTimer { return time.AfterFunc(d, f) }

// presence is a machine's state as webhook receivers see it.
type presence int

const (
	presenceUnknown presence = iota
	presenceOnline
	presenceOffline
)

// pollBegins records an open poll of name. The first poll of a machine that
// is unknown or offline emits machine.online. A pending offline check is
// cancelled, so a re-poll inside the grace window emits nothing.
//
// Presence events are emitted while h.mu is held, so receivers get them in
// the order of the transitions (an offline check that loses the lock to a
// new poll can never be delivered after that poll's machine.online).
// Notifier.Emit only queues (webhooks drops when its queue is full), so
// holding the lock across it is cheap.
func (h *Hub) pollBegins(name string) *agentConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.conn(name)
	h.cancelOfflineLocked(c)
	c.polling++
	if c.presence != presenceOnline {
		c.presence = presenceOnline
		h.emit("machine.online", map[string]string{"machine": name})
	}
	return c
}

// pollEnds records the end of a poll. When it was the machine's last open
// poll, the offline check is armed for the grace window. A connection the
// hub has already forgotten (forgetMachine) arms nothing.
func (h *Hub) pollEnds(name string, c *agentConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c.polling--
	c.lastPoll = h.now()
	if c.polling == 0 && h.conns[name] == c {
		h.armOfflineLocked(name, c)
	}
}

// cancelOfflineLocked stops the machine's pending offline check, if any. The
// generation bump also disarms a check whose timer already fired and is
// waiting for h.mu.
func (h *Hub) cancelOfflineLocked(c *agentConn) {
	c.offlineGen++
	if c.offline != nil {
		c.offline.Stop()
		c.offline = nil
	}
}

// armOfflineLocked (re)starts the machine's single offline check for the
// whole grace window.
func (h *Hub) armOfflineLocked(name string, c *agentConn) {
	h.armOfflineAfterLocked(name, c, h.cfg.OfflineAfter)
}

// armOfflineAfterLocked (re)starts the machine's single offline check to run
// after d.
func (h *Hub) armOfflineAfterLocked(name string, c *agentConn, d time.Duration) {
	h.cancelOfflineLocked(c)
	if h.stopped {
		return
	}
	gen := c.offlineGen
	c.offline = h.cfg.afterFunc(d, func() { h.offlineDue(name, c, gen) })
}

// offlineDue runs when a grace window ends. It emits machine.offline only for
// the check still armed, of a connection the hub still tracks, for a machine
// that is online, has no open poll and has no dotfiles job in hand (the child
// does not poll while it runs one; endDotfilesJob arms the check again when
// the job is over).
func (h *Hub) offlineDue(name string, c *agentConn, gen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.conns[name] != c || c.offlineGen != gen || c.polling != 0 || c.presence != presenceOnline || c.dotfilesJob != "" {
		return
	}
	c.offline = nil
	c.presence = presenceOffline
	h.emit("machine.offline", map[string]string{"machine": name})
}

// endDotfilesJob ends pj as c's dotfiles job in hand (answered, withdrawn or
// timed out), so the machine takes relays again, and with no open poll arms
// the offline check that offlineDue skipped while the job was in hand. A
// connection forgotten meanwhile (forgetMachine) arms nothing.
//
// A job a poll handed over counts as the last sign of life, as pollEnds does
// when the last poll ends: lastPoll is now, so a child that died during the
// job is reported machine.offline once, OfflineAfter after the job ended. A
// job no poll took (withdrawn after its queue wait, cancelled or refused
// before delivery) is no sign of life: lastPoll stays the end of the last
// real poll, and the check runs when the grace window from it ends (at once
// when it ended during the queue wait). So dotfiles relays to a silent
// machine never keep it online: once that window is over, the next relay
// gets ErrAgentOffline.
func (h *Hub) endDotfilesJob(c *agentConn, pj *pendingJob) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.dotfilesJob != pj.job.ID {
		return
	}
	c.dotfilesJob = ""
	if pj.delivered {
		c.lastPoll = h.now()
	}
	if c.polling != 0 || h.conns[pj.agent] != c {
		return
	}
	if pj.delivered {
		h.armOfflineLocked(pj.agent, c)
		return
	}
	left := c.lastPoll.Add(h.cfg.OfflineAfter).Sub(h.now())
	h.armOfflineAfterLocked(pj.agent, c, max(left, 0))
}

// forgetMachine drops what the hub keeps in memory about a machine name, so a
// machine newly enrolled under it starts clean (decision D18): its presence
// is unknown again, with no pending offline check or trailing inventory
// event, no upload or package report budget, no budget or stamp of
// capability announcements and no last-seen time of the machine that had the
// name before. If that earlier machine still counted as online,
// machine.offline closes its session first, so online and offline keep
// alternating for the name.
func (h *Hub) forgetMachine(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.conns[name]; c != nil {
		h.cancelOfflineLocked(c)
		if c.presence == presenceOnline && !h.stopped {
			h.emit("machine.offline", map[string]string{"machine": name})
		}
		delete(h.conns, name)
	}
	h.dropInventoryStateLocked(name)
	delete(h.caps, name)
	delete(h.seen, name)
}

// machineLeft drops the inventory bookkeeping of a machine that revoked
// itself (agent leave): no trailing machine.inventory_changed is emitted for
// it, and its upload and package report budgets go, as does its
// announcement bookkeeping. Its presence runs its course: the offline check
// armed when its last poll ended reports it offline.
func (h *Hub) machineLeft(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropInventoryStateLocked(name)
	delete(h.caps, name)
}

// dropInventoryStateLocked cancels name's trailing inventory event and drops
// its upload and package report budgets.
func (h *Hub) dropInventoryStateLocked(name string) {
	if ev := h.invEvents[name]; ev != nil {
		ev.cancel()
		delete(h.invEvents, name)
	}
	delete(h.uploads, name)
	delete(h.reports, name)
}

// stopTimers stops every pending offline check and trailing inventory event
// and arms no new one: a stopped hub emits nothing more by itself. (The
// window of a write whose caller left still closes when due, within
// RelayTimeout, and then only drops the job, silently.) Called by
// RunningHub.Close before the listeners go down.
func (h *Hub) stopTimers() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	for _, c := range h.conns {
		h.cancelOfflineLocked(c)
	}
	for _, ev := range h.invEvents {
		ev.cancel()
	}
}
