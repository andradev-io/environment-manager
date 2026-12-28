package agentproc

import (
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
)

// maxLog is the size at which agent.log becomes agent.log.1, so a background
// agent that cannot reach its parent for months never fills the disk.
const maxLog = 1 << 20

// OpenLog opens the background agent's log in dir for appending (mode 0600).
func OpenLog(dir string) (io.WriteCloser, error) { return openLog(dir, maxLog) }

func openLog(dir string, limit int64) (*rotatingLog, error) {
	l := &rotatingLog{path: filepath.Join(dir, LogFile), limit: limit}
	return l, l.open()
}

// CrashFile holds the trace of a background agent that crashed.
const CrashFile = "agent-crash.log"

// KeepCrashes makes the Go runtime write a crash of this process to CrashFile
// in dir, as nothing shows its stderr. Best effort: without it the agent runs
// the same. The trace of an earlier crash is replaced only by a new agent.
func KeepCrashes(dir string) {
	f, err := os.OpenFile(filepath.Join(dir, CrashFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	defer f.Close() // the runtime keeps a duplicate
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
}

type rotatingLog struct {
	path  string
	limit int64

	mu   sync.Mutex
	f    *os.File
	size int64
}

func (l *rotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, fi.Size()
	return nil
}

func (l *rotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, os.ErrClosed
	}
	if l.size > 0 && l.size+int64(len(p)) > l.limit {
		l.f.Close()
		_ = os.Rename(l.path, l.path+".1") // someone reads it: keep appending
		if err := l.open(); err != nil {
			l.f = nil
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
