package prompt

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// MaxLine is the longest answer kept; longer lines are read to their end and
// rejected with ErrLineTooLong.
const MaxLine = 4096

// ErrLineTooLong: the answer was longer than MaxLine bytes.
var ErrLineTooLong = errors.New("the answer is too long")

// pollInterval is how often a waiting read looks at the context where the
// operating system offers no way to wake it (select timeout on Unix, pipe
// peeking on Windows).
const pollInterval = 50 * time.Millisecond

// cancelWait bounds how long a cancelled background read is waited for
// after asking the system to abort it.
const cancelWait = 500 * time.Millisecond

// Reader reads answers from a file, one byte at a time, honouring a context.
//
// How a read waits, so that nothing later steals input from a child process:
//
//   - Unix (tty, pipe, file): select(2) on the descriptor with a short
//     timeout, then read(2) of one byte only once it is readable. No read is
//     ever left pending: a cancel simply stops waiting.
//   - Windows pipe (redirected stdin, mintty and Git Bash ptys): the pipe is
//     peeked and one byte is read only when one is available. No read is left
//     pending either.
//   - Windows console: the console has no "readable" test that matches line
//     input, so the read blocks in a goroutine and a cancel asks Windows to
//     abort it (CancelIoEx). If Windows does not abort it within cancelWait,
//     the read stays pending (Pending reports it) and the byte it returns
//     later is kept for this Reader's next read; it is lost to any other
//     reader of the console. The wizard starts nothing after a cancel, so
//     this is acceptable there; it needs a check on a real console.
//   - Other files and systems: a goroutine read, kept pending the same way.
//
// A Reader is meant to be the only reader of its file while the wizard asks
// questions; use one Reader for a whole run.
type Reader struct {
	f *os.File

	mu       sync.Mutex
	inflight chan byteResult // a background read whose result nobody took yet
	held     []byte          // bytes read after a cancel, returned first

	// testing knobs
	forceAsync  bool   // use the goroutine read even where select/peek work
	asyncCancel func() // replaces the system cancel of an async read
	eofGrace    time.Duration
}

type byteResult struct {
	b   byte
	n   int
	err error
}

// NewReader returns a Reader for f (normally os.Stdin).
func NewReader(f *os.File) *Reader {
	return &Reader{f: f, eofGrace: defaultEOFGrace(f)}
}

// File is the file the Reader reads.
func (r *Reader) File() *os.File { return r.f }

// Pending reports whether a cancelled read could not be aborted and is still
// waiting for input (Windows console only, see Reader).
func (r *Reader) Pending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inflight != nil
}

// discardHeld drops the bytes a cancelled read returned late (kept for the
// next read) and returns how many there were.
func (r *Reader) discardHeld() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.held)
	r.held = nil
	return n
}

// ReadLine reads up to and including the next newline and returns the line
// without "\n" or "\r\n". At end of input it returns what it read and io.EOF.
// A cancelled ctx returns ctx.Err(). Nothing after the newline is read.
func (r *Reader) ReadLine(ctx context.Context) (string, error) {
	if r == nil || r.f == nil {
		return "", io.EOF
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var line []byte
	tooLong := false
	for {
		b, err := r.next(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				// On a Windows console, Ctrl-C ends the console read like end
				// of input, a moment before the signal arrives: give the
				// signal the chance to cancel ctx, so it is not taken as EOF.
				if r.eofGrace > 0 && ctx.Err() == nil {
					t := time.NewTimer(r.eofGrace)
					select {
					case <-ctx.Done():
					case <-t.C:
					}
					t.Stop()
				}
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return string(line), io.EOF
			}
			return "", err
		}
		if b == '\n' {
			if tooLong {
				return "", ErrLineTooLong
			}
			if n := len(line); n > 0 && line[n-1] == '\r' {
				line = line[:n-1]
			}
			return string(line), nil
		}
		if len(line) < MaxLine {
			line = append(line, b)
		} else {
			tooLong = true
		}
	}
}

func (r *Reader) next(ctx context.Context) (byte, error) {
	if len(r.held) > 0 {
		b := r.held[0]
		r.held = r.held[1:]
		return b, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r.forceAsync {
		return r.readAsync(ctx, r.asyncCancel)
	}
	return r.readByte(ctx)
}

// readAsync reads one byte in a goroutine (or takes the result of the one
// still pending) and waits for it or for ctx. On cancel it calls cancel (if
// any) and waits up to cancelWait for the read to end; a byte read in that
// moment is kept in held.
func (r *Reader) readAsync(ctx context.Context, cancel func()) (byte, error) {
	for {
		if r.inflight == nil {
			ch := make(chan byteResult, 1)
			r.inflight = ch
			f := r.f
			go func() {
				var buf [1]byte
				n, err := f.Read(buf[:])
				ch <- byteResult{b: buf[0], n: n, err: err}
			}()
		}
		select {
		case res := <-r.inflight:
			r.inflight = nil
			if res.n == 1 {
				return res.b, nil
			}
			if res.err != nil {
				return 0, res.err
			}
			continue // zero bytes, no error: read again
		case <-ctx.Done():
			if cancel != nil {
				cancel()
			}
			t := time.NewTimer(cancelWait)
			select {
			case res := <-r.inflight:
				r.inflight = nil
				if res.n == 1 {
					r.held = append(r.held, res.b)
				}
			case <-t.C: // still pending: see Pending
			}
			t.Stop()
			return 0, ctx.Err()
		}
	}
}

// sleepCtx waits d or until ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
