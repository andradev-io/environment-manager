package proc

import (
	"io"
	"os"
	"time"
)

// cappedBuffer keeps at most limit bytes and swallows the rest, so the
// program never blocks or fails on a full pipe.
type cappedBuffer struct {
	limit    int
	data     []byte
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	kept := p
	if room := c.limit - len(c.data); len(p) > room {
		c.overflow = true
		kept = p[:max(room, 0)]
	}
	c.data = append(c.data, kept...)
	return len(p), nil
}

// outputs owns the pipes between a child and the writers it was given. exec
// copies into a non-file writer itself, but then cannot tell a process that
// kept the pipe open once the program exited with a non-zero code; with our
// own pipes the exit code and the held pipe are both known.
type outputs struct {
	childEnds []*os.File
	drains    []drain
}

type drain struct {
	r    *os.File
	done chan struct{}
}

// add returns what to give exec for w: nil stays nil (the null device), an
// *os.File is passed through as is (the child gets the file or terminal
// itself), anything else gets a pipe copied into w.
func (o *outputs) add(w io.Writer) (*os.File, error) {
	if w == nil {
		return nil, nil
	}
	if f, ok := w.(*os.File); ok {
		if f == nil {
			return nil, nil
		}
		return f, nil
	}
	r, childEnd, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	d := drain{r: r, done: make(chan struct{})}
	go func() {
		_, _ = io.Copy(w, r)
		close(d.done)
	}()
	o.childEnds = append(o.childEnds, childEnd)
	o.drains = append(o.drains, d)
	return childEnd, nil
}

// closeChildEnds closes this process's copy of the child's ends; call it
// after Start, whether Start worked or not.
func (o *outputs) closeChildEnds() {
	for _, f := range o.childEnds {
		_ = f.Close()
	}
	o.childEnds = nil
}

// wait waits at most delay, in total, for every pipe to reach end of file
// (after the program exited), then closes the read ends. It reports whether
// some pipe was still held open by another process; that pipe is closed, so
// such a process gets a broken pipe if it writes again.
func (o *outputs) wait(delay time.Duration) (keptOpen bool) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for _, d := range o.drains {
		if keptOpen {
			break
		}
		select {
		case <-d.done:
		case <-timer.C:
			keptOpen = true
		}
	}
	for _, d := range o.drains {
		_ = d.r.Close()
	}
	for _, d := range o.drains {
		<-d.done
	}
	o.drains = nil
	return keptOpen
}

// waitDelay is Spec.WaitDelay or the default.
func waitDelay(s Spec) time.Duration {
	if s.WaitDelay > 0 {
		return s.WaitDelay
	}
	return DefaultWaitDelay
}
