package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// Audit log (phase C4): one JSON object per line in
// <parentDir>/audit.jsonl, append-only, 0600, never a variable VALUE —
// entries carry names (machine, op, profile, variable, tags) and the result.
// Rotation: before an append that would push the file past maxAuditBytes,
// the file is renamed audit-<unixnano>.jsonl and only the newest rotations
// are kept alongside the current file.

const (
	maxAuditBytes     = 1 << 20 // 1 MiB
	maxAuditRotations = 4
)

// auditEntry is one audit line. Variable holds the NAME only; tags are set
// for fan-out writes.
type auditEntry struct {
	Ts       string   `json:"ts"`
	Who      string   `json:"who"`
	Machine  string   `json:"machine"`
	Op       string   `json:"op"`
	Profile  string   `json:"profile"`
	Variable string   `json:"variable,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Result   string   `json:"result"`
	Error    string   `json:"error,omitempty"`
}

// auditLogger appends JSON lines under a mutex. maxBytes is the rotation
// threshold, overridable in tests.
type auditLogger struct {
	path     string
	maxBytes int
	mu       sync.Mutex
}

func newAuditLogger(parentDir string) *auditLogger {
	return &auditLogger{path: filepath.Join(parentDir, "audit.jsonl"), maxBytes: maxAuditBytes}
}

// auditFor returns the shared logger for a parent directory (apiHandlers'
// struct lives in handler.go, which another work package owns, so the
// logger hangs off a package-level registry keyed by directory).
var (
	auditMu      sync.Mutex
	auditLoggers = map[string]*auditLogger{}
)

func auditFor(parentDir string) *auditLogger {
	auditMu.Lock()
	defer auditMu.Unlock()
	a, ok := auditLoggers[parentDir]
	if !ok {
		a = newAuditLogger(parentDir)
		auditLoggers[parentDir] = a
	}
	return a
}

// record fills the defaults and appends; failures are logged, never fatal.
func (h *apiHandlers) record(e auditEntry) {
	if e.Ts == "" {
		e.Ts = time.Now().UTC().Format(time.RFC3339)
	}
	if e.Who == "" {
		e.Who = "admin"
	}
	if err := auditFor(h.parentDir).Append(e); err != nil {
		h.log.Printf("audit append failed: %v", err)
	}
}

// Append marshals the entry and appends it. Rotation happens before the
// append that would overflow, under the same lock.
func (a *auditLogger) Append(e auditEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := os.Stat(a.path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		st = nil
	}
	if st != nil && st.Size()+int64(len(line)) > int64(a.maxBytes) {
		if err := a.rotateLocked(); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// rotateLocked renames the current file (called only when an overflow is
// already known) and trims old rotations.
func (a *auditLogger) rotateLocked() error {
	base := strings.TrimSuffix(a.path, ".jsonl")
	rot := base + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + ".jsonl"
	for i := 1; ; i++ {
		if _, err := os.Lstat(rot); os.IsNotExist(err) {
			break
		}
		rot = base + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(i) + ".jsonl"
	}
	if err := os.Rename(a.path, rot); err != nil {
		return err
	}
	return a.trimLocked(base)
}

// trimLocked keeps only the maxAuditRotations newest rotated files.
func (a *auditLogger) trimLocked(base string) error {
	matches, err := filepath.Glob(base + "-*.jsonl")
	if err != nil {
		return nil
	}
	if len(matches) <= maxAuditRotations {
		return nil
	}
	sort.Strings(matches) // unixnano suffixes sort chronologically
	for _, old := range matches[:len(matches)-maxAuditRotations] {
		if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// auditRelay appends one audit entry for a single-machine write when the
// handler built one (ae nil means no audit for this call). result false
// carries errText (names only — relay errors and child refusals never hold
// a value).
func (h *apiHandlers) auditRelay(ae *auditEntry, ok bool, errText string) {
	if ae == nil {
		return
	}
	if ok {
		ae.Result = "ok"
	} else {
		ae.Result = "error"
		ae.Error = errText
	}
	h.record(*ae)
}

// relayAuditMessage maps a relay transport error to a short audit message
// (names only).
func relayAuditMessage(err error) string {
	switch {
	case err == remote.ErrAgentOffline:
		return "offline"
	case err == remote.ErrAgentNotFound:
		return "machine not found"
	case err == remote.ErrAgentReadOnly:
		return "agent is read-only"
	case err == remote.ErrAgentNoHosts:
		return "hosts editing was not granted"
	case err == remote.ErrRelayTimeout:
		return "agent did not answer in time"
	}
	return "relay failed"
}

// readAuditLines returns up to limit entries newest-first from the current
// file (the file is chronological, so newest-first is the reversed order).
func readAuditLines(path string, limit int) ([]auditEntry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []auditEntry{}, nil
		}
		return nil, err
	}
	var entries []auditEntry
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e auditEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			entries = append(entries, e)
		}
	}
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}
