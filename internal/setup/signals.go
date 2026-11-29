package setup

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

// signals owns Ctrl-C (and on Unix SIGTERM and SIGHUP) for a whole run.
//
// The first signal cancels the run context: start nothing more (each running
// operation decides what to stop; an installer is never killed). A second
// signal exits at once with code 130, unless an operation holds IO.Hold: then
// envmgr only says it is waiting.
type signals struct {
	cancel     context.CancelFunc
	out        io.Writer // the runner's synchronised stderr
	exit       func(int)
	beforeExit func()

	mu     sync.Mutex
	count  int
	holds  map[int]string
	nextID int

	stopOnce sync.Once
	stopCh   chan struct{}
	done     chan struct{}
	unsub    func()
}

func startSignals(ch <-chan os.Signal, cancel context.CancelFunc, out io.Writer, exit func(int), beforeExit func()) *signals {
	s := &signals{cancel: cancel, out: out, exit: exit, beforeExit: beforeExit,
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
			s.handle()
		}
	}
}

func (s *signals) handle() {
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
		if s.beforeExit != nil {
			s.beforeExit()
		}
		s.exit(130)
	}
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

// hold is IO.Hold.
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

// received is the number of signals so far.
func (s *signals) received() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count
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
