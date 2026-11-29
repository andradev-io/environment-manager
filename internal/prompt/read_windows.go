package prompt

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procPeekNamedPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// consoleEOFGrace: Ctrl-C at a console read ends it like end of input, a
// moment before the signal reaches the process (see ReadLine).
const consoleEOFGrace = 250 * time.Millisecond

func defaultEOFGrace(f *os.File) time.Duration {
	if f == nil {
		return 0
	}
	if t, err := windows.GetFileType(windows.Handle(f.Fd())); err == nil && t == windows.FILE_TYPE_CHAR {
		return consoleEOFGrace
	}
	return 0
}

// readByte reads one byte. A pipe is peeked until a byte is there, so no read
// is left pending after a cancel; a console read blocks in a goroutine and a
// cancel aborts it with CancelIoEx (see Reader for the limit); a disk file
// never blocks.
func (r *Reader) readByte(ctx context.Context) (byte, error) {
	h := windows.Handle(r.f.Fd())
	t, err := windows.GetFileType(h)
	if err != nil {
		t = windows.FILE_TYPE_UNKNOWN
	}
	switch t {
	case windows.FILE_TYPE_PIPE:
		return r.readPipe(ctx, h)
	case windows.FILE_TYPE_CHAR:
		return r.readAsync(ctx, func() { _ = windows.CancelIoEx(h, nil) })
	case windows.FILE_TYPE_DISK:
		return r.readDirect()
	default:
		return r.readAsync(ctx, func() { _ = windows.CancelIoEx(h, nil) })
	}
}

func (r *Reader) readDirect() (byte, error) {
	var buf [1]byte
	for {
		n, err := r.f.Read(buf[:])
		if n == 1 {
			return buf[0], nil
		}
		if err != nil {
			return 0, err
		}
	}
}

// readPipe waits until the pipe holds at least one byte (or its writer is
// gone), then reads exactly one.
func (r *Reader) readPipe(ctx context.Context, h windows.Handle) (byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		var avail uint32
		ok, _, callErr := procPeekNamedPipe.Call(uintptr(h), 0, 0, 0, uintptr(unsafe.Pointer(&avail)), 0)
		if ok == 0 {
			if errors.Is(callErr, windows.ERROR_BROKEN_PIPE) {
				return 0, io.EOF
			}
			// Not peekable after all: fall back to a cancellable blocking read.
			return r.readAsync(ctx, func() { _ = windows.CancelIoEx(h, nil) })
		}
		if avail > 0 {
			return r.readDirect()
		}
		if err := sleepCtx(ctx, pollInterval); err != nil {
			return 0, err
		}
	}
}
