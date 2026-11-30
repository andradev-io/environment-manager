//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package prompt

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// fdSetSize is FD_SETSIZE; select(2) cannot watch a higher descriptor.
const fdSetSize = 1024

func defaultEOFGrace(*os.File) time.Duration { return 0 }

// readByte waits with select(2) until the descriptor is readable or ctx is
// done, then reads exactly one byte with read(2). No read is left pending
// after a cancel. Descriptors select cannot watch fall back to readAsync.
func (r *Reader) readByte(ctx context.Context) (byte, error) {
	rc, err := r.f.SyscallConn()
	if err != nil {
		return r.readAsync(ctx, nil)
	}
	var (
		b        byte
		rerr     error
		fallback bool
	)
	cerr := rc.Control(func(fd uintptr) {
		ifd := int(fd)
		if ifd < 0 || ifd >= fdSetSize {
			fallback = true
			return
		}
		for {
			if err := ctx.Err(); err != nil {
				rerr = err
				return
			}
			var set unix.FdSet
			set.Zero()
			set.Set(ifd)
			tv := unix.NsecToTimeval(int64(pollInterval))
			n, err := unix.Select(ifd+1, &set, nil, nil, &tv)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				rerr = err
				return
			}
			if n == 0 || !set.IsSet(ifd) {
				continue
			}
			var buf [1]byte
			m, err := unix.Read(ifd, buf[:])
			switch {
			case errors.Is(err, unix.EINTR), errors.Is(err, unix.EAGAIN):
				continue
			case err != nil:
				rerr = err
				return
			case m == 0:
				rerr = io.EOF
				return
			}
			b = buf[0]
			return
		}
	})
	if cerr != nil {
		return 0, cerr
	}
	if fallback {
		return r.readAsync(ctx, nil)
	}
	return b, rerr
}
