package install

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/andradev-io/environment-manager/internal/prompt"
)

// cancelSignals end a run the same way (syscall defines them on every OS;
// on Windows only os.Interrupt is ever delivered).
var cancelSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// signals owns Ctrl-C for the command (phase 5 plan, section 3.3): the first
// signal cancels the context, which means "start nothing more" (an installer
// that runs is waited for, never killed); a second one exits with 130 at
// once, unless an installer holds the terminal (Terminal.Hold): then envmgr
// only says it is waiting.
type signals struct {
	cancel context.CancelFunc
	out    io.Writer
	exit   func(int)

	mu     sync.Mutex
	count  int
	holds  map[int]string
	nextID int

	stopCh chan struct{}
	done   chan struct{}
	unsub  func()
	once   sync.Once
}

// startSignals watches ch (nil: the process's own signals).
func startSignals(ch <-chan os.Signal, cancel context.CancelFunc, out io.Writer, exit func(int)) *signals {
	s := &signals{cancel: cancel, out: out, exit: exit, holds: map[int]string{}, stopCh: make(chan struct{}), done: make(chan struct{})}
	if ch == nil {
		own := make(chan os.Signal, 4)
		signal.Notify(own, cancelSignals...)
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
		fmt.Fprintf(s.out, "\nInterrupted: starting nothing more. Waiting for %s to finish; it must not be interrupted, so Ctrl-C again does not stop it.\n", held)
	case n == 1:
		s.cancel()
		fmt.Fprintln(s.out, "\nInterrupted: starting nothing more. Press Ctrl-C again to stop at once.")
	case held != "":
		fmt.Fprintf(s.out, "\nWaiting for %s to finish; it must not be interrupted. envmgr stops after it.\n", held)
	default:
		fmt.Fprintln(s.out, "\nStopped.")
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
		r[i] = prompt.Printable(s.holds[id])
	}
	return strings.Join(r, ", ")
}

// hold is install.Terminal.Hold.
func (s *signals) hold(reason string) func() {
	if reason == "" {
		reason = "an installer"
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
	s.once.Do(func() {
		if s.unsub != nil {
			s.unsub()
		}
		close(s.stopCh)
		<-s.done
	})
}
