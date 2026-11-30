package installcmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
)

// signals owns Ctrl-C (and on Unix SIGTERM and SIGHUP) for one install
// command, with the rules of the setup wizard's runner (phase 5 plan, section
// 3.3; internal/setup/signals.go):
//
//   - The first signal cancels the run context: start nothing more. The
//     engine waits for a running installer (never killed), verifies it, and
//     reports the rest as not run.
//   - A second signal ends envmgr at once with 130, unless something holds
//     Terminal.Hold (an installer, sudo): then envmgr only says it is waiting.
//
// The engine installs no handler of its own; this is the only one.
type signals struct {
	cancel context.CancelFunc
	out    io.Writer
	exit   func(int)
	// handled, when set (tests), receives the signal count after each
	// signal was handled.
	handled chan<- int

	mu     sync.Mutex
	count  int
	holds  map[int]string
	nextID int

	stopOnce sync.Once
	stopCh   chan struct{}
	done     chan struct{}
	unsub    func()
}

func startSignals(ch <-chan os.Signal, cancel context.CancelFunc, out io.Writer, exit func(int), handled chan<- int) *signals {
	s := &signals{cancel: cancel, out: out, exit: exit, handled: handled,
		holds: map[int]string{}, stopCh: make(chan struct{}), done: make(chan struct{})}
	if ch == nil {
		own := make(chan os.Signal, 4)
		signal.Notify(own, runSignals...)
		s.unsub = func() { signal.Stop(own) }
		ch = own
	}
	go s.loop(ch)
	return s
}

func (s *signals) loop(ch <-chan os.Signal) {
	defer close(s.done)
	for {
		select {
		case <-s.stopCh:
			return
		case _, ok := <-ch:
			if !ok {
				<-s.stopCh
				return
			}
			n := s.handle()
			if s.handled != nil {
				s.handled <- n
			}
		}
	}
}

func (s *signals) handle() int {
	s.mu.Lock()
	s.count++
	n := s.count
	held := s.heldLocked()
	s.mu.Unlock()
	switch {
	case n == 1 && held != "":
		s.cancel()
		fmt.Fprintf(s.out, "\nInterrupted: starting nothing more. Waiting for %s to finish; it must not be interrupted, so Ctrl-C again does not stop it. envmgr stops after it.\n", held)
	case n == 1:
		s.cancel()
		fmt.Fprintln(s.out, "\nInterrupted: starting nothing more; what is running now finishes first. Press Ctrl-C again to stop at once.")
	case held != "":
		fmt.Fprintf(s.out, "\nWaiting for %s to finish; it must not be interrupted. envmgr stops after it.\n", held)
	default:
		fmt.Fprintln(s.out, "\nStopped.")
		s.exit(130)
	}
	return n
}

func (s *signals) heldLocked() string {
	if len(s.holds) == 0 {
		return ""
	}
	ids := make([]int, 0, len(s.holds))
	for id := range s.holds {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	r := make([]string, len(ids))
	for i, id := range ids {
		r[i] = printable(s.holds[id])
	}
	return strings.Join(r, ", ")
}

// hold is install.Terminal.Hold: while held, a second signal does not end
// envmgr.
func (s *signals) hold(reason string) func() {
	if reason == "" {
		reason = "a program"
	}
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.holds[id] = reason
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.holds, id)
			s.mu.Unlock()
		})
	}
}

func (s *signals) stop() {
	s.stopOnce.Do(func() {
		if s.unsub != nil {
			s.unsub()
		}
		close(s.stopCh)
		<-s.done
	})
}
