//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package prompt

import (
	"context"
	"os"
	"time"
)

func defaultEOFGrace(*os.File) time.Duration { return 0 }

// readByte: no way to wait for input here, so the read runs in a goroutine and
// stays pending after a cancel (see Reader).
func (r *Reader) readByte(ctx context.Context) (byte, error) { return r.readAsync(ctx, nil) }
