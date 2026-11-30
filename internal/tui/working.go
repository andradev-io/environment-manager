package tui

import (
	"context"
	"fmt"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// jobs tracks the asynchronous work of every screen (work that may run
// gopass, contact a config server or read the OS key store), so that
// App.Shutdown can cancel it and wait until each work function has returned.
// Bubble Tea does not wait for running commands when the program ends, so
// without this a gopass started by a command could outlive envmgr.
//
// A screen starts work with start and keeps the returned job's generation:
// a message whose generation is not the screen's current one comes from
// cancelled (stale) work and is dropped. The work function runs on a Bubble
// Tea goroutine: it must not touch screen state, only what it was given.
type jobs struct {
	mu      sync.Mutex
	nextGen uint64
	live    map[uint64]*job
	closed  bool // Shutdown ran: new work never starts
}

type jobState int

const (
	jobPending  jobState = iota // command returned, not executed yet
	jobRunning                  // work function running
	jobFinished                 // returned, or cancelled before it began
)

// job is one unit of asynchronous work.
type job struct {
	gen     uint64
	started time.Time
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{} // closed when the work function returned (or never will run)
	state   jobState
}

func newJobs() *jobs { return &jobs{live: map[uint64]*job{}} }

// start registers work and returns its job and the command that runs it. The
// command yields work's message, or nil when the job was cancelled before
// Bubble Tea executed the command (work then never runs).
func (j *jobs) start(work func(ctx context.Context, gen uint64) tea.Msg) (*job, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	j.mu.Lock()
	j.nextGen++
	jb := &job{gen: j.nextGen, started: time.Now(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	if j.closed {
		cancel()
		jb.state = jobFinished
		close(jb.done)
	} else {
		j.live[jb.gen] = jb
	}
	j.mu.Unlock()
	return jb, func() tea.Msg {
		if !j.begin(jb) {
			return nil
		}
		defer j.finish(jb)
		return work(jb.ctx, jb.gen)
	}
}

// begin marks jb as running; false when it was cancelled before it began.
func (j *jobs) begin(jb *job) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if jb.state != jobPending {
		return false // cancelled before it began, or already ran
	}
	if jb.ctx.Err() != nil {
		j.finishLocked(jb)
		return false
	}
	jb.state = jobRunning
	return true
}

func (j *jobs) finish(jb *job) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.finishLocked(jb)
}

func (j *jobs) finishLocked(jb *job) {
	if jb.state == jobFinished {
		return
	}
	jb.state = jobFinished
	jb.cancel()
	close(jb.done)
	delete(j.live, jb.gen)
}

// cancel cancels jb. A job that has not begun is finished at once; a running
// one finishes when its work function returns.
func (j *jobs) cancel(jb *job) {
	if jb == nil {
		return
	}
	jb.cancel()
	j.mu.Lock()
	defer j.mu.Unlock()
	if jb.state == jobPending {
		j.finishLocked(jb)
	}
}

// cancelAll cancels every live job.
func (j *jobs) cancelAll() {
	j.mu.Lock()
	all := make([]*job, 0, len(j.live))
	for _, jb := range j.live {
		all = append(all, jb)
	}
	j.mu.Unlock()
	for _, jb := range all {
		j.cancel(jb)
	}
}

// running reports how many jobs have not finished.
func (j *jobs) running() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.live)
}

// shutdown stops new work, cancels every job and waits up to timeout for all
// of them to finish. It returns an error when some did not finish in time.
func (j *jobs) shutdown(timeout time.Duration) error {
	j.mu.Lock()
	j.closed = true
	j.mu.Unlock()
	j.cancelAll()

	j.mu.Lock()
	waiting := make([]*job, 0, len(j.live))
	for _, jb := range j.live {
		waiting = append(waiting, jb)
	}
	j.mu.Unlock()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for _, jb := range waiting {
		select {
		case <-jb.done:
		case <-deadline.C:
			if n := j.running(); n > 0 {
				return fmt.Errorf("%d cancelled operation(s) did not stop within %s", n, timeout)
			}
			return nil
		}
	}
	return nil
}
