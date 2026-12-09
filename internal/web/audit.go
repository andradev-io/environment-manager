package web

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// Audit log (phase C4, D12): one JSON object per line in
// <parentDir>/audit.jsonl, append-only, 0600, never a variable VALUE —
// entries carry names (machine, op, profile, variable, tags, group, target),
// who made the change ("admin" or "token:<name>") and the result.
// Rotation: before an append that would push the file past maxBytes, the
// file is renamed audit-<unixnano>.jsonl and only the newest rotations are
// kept alongside the current file. A failed rotation never costs the entry:
// it is appended to the current file and the next append tries again.

const (
	maxAuditBytes     = 1 << 20 // 1 MiB
	maxAuditRotations = 4
	// hdlAuditTextMax bounds every text field of an audit entry (D12), so a
	// request or a child can never write a line large enough to rotate the
	// history away, and the panel never renders a wall of text.
	hdlAuditTextMax = 256
	// hdlMaxEntryTags bounds the tags of one entry (a fan-out request may
	// name at most hdlMaxFanoutTags; see api_fanout.go).
	hdlMaxEntryTags = hdlMaxFanoutTags
)

// auditEntry is one audit line. Variable holds the NAME only; tags are set
// for fan-out writes and tag changes; group and target name the object of a
// hosts, grant, template, token or webhook operation. None of them ever
// holds a value, a token, a secret, a TOTP code or a hash.
type auditEntry struct {
	Ts       string   `json:"ts"`
	Who      string   `json:"who"`
	Machine  string   `json:"machine"`
	Op       string   `json:"op"`
	Profile  string   `json:"profile"`
	Variable string   `json:"variable,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Group    string   `json:"group,omitempty"`
	Target   string   `json:"target,omitempty"`
	Result   string   `json:"result"`
	Error    string   `json:"error,omitempty"`
}

// auditLogger appends JSON lines under a mutex. maxBytes is the rotation
// threshold, overridable in tests; renameHook and removeHook replace
// os.Rename and os.Remove in tests that make a rotation fail.
type auditLogger struct {
	path       string
	maxBytes   int
	mu         sync.Mutex
	renameHook func(oldPath, newPath string) error
	removeHook func(path string) error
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

// record fills the defaults, bounds every field and appends; a failure is
// logged, never fatal (the change it describes has already happened).
func (h *apiHandlers) record(e auditEntry) {
	if e.Ts == "" {
		e.Ts = time.Now().UTC().Format(time.RFC3339)
	}
	if e.Who == "" {
		e.Who = "admin"
	}
	if err := auditFor(h.parentDir).Append(hdlBoundEntry(e)); err != nil {
		h.log.Printf("audit: %v", err)
	}
}

// hdlAudit records e as made by the request's caller: "admin" for the
// session, "token:<name>" for an API token (requestActor).
func (h *apiHandlers) hdlAudit(r *http.Request, e auditEntry) {
	e.Who = requestActor(r)
	h.record(e)
}

// hdlAuditResult completes e with the outcome and records it as the
// request's caller. A nil e records nothing (dry runs change nothing).
// errText is a short reason with names only; it is bounded like every
// other field.
func (h *apiHandlers) hdlAuditResult(r *http.Request, e *auditEntry, ok bool, errText string) {
	if e == nil {
		return
	}
	ae := *e
	if ok {
		ae.Result = "ok"
		ae.Error = ""
	} else {
		ae.Result = "error"
		ae.Error = errText
	}
	h.hdlAudit(r, ae)
}

// hdlAuditText makes s safe for one audit field or log name: control and
// format characters (newlines, terminal escapes, bidi overrides) become
// spaces, so a line can never be split or disguised, and the text is cut to
// hdlAuditTextMax bytes on a rune boundary, ending in "..." when cut.
func hdlAuditText(s string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	if len(clean) <= hdlAuditTextMax {
		return clean
	}
	cut := hdlAuditTextMax - len("...")
	for cut > 0 && !utf8.RuneStart(clean[cut]) {
		cut--
	}
	return clean[:cut] + "..."
}

// hdlBoundEntry applies hdlAuditText to every text field and keeps at most
// hdlMaxEntryTags tags. The caller's tag slice is never modified.
func hdlBoundEntry(e auditEntry) auditEntry {
	e.Ts = hdlAuditText(e.Ts)
	e.Who = hdlAuditText(e.Who)
	e.Machine = hdlAuditText(e.Machine)
	e.Op = hdlAuditText(e.Op)
	e.Profile = hdlAuditText(e.Profile)
	e.Variable = hdlAuditText(e.Variable)
	e.Group = hdlAuditText(e.Group)
	e.Target = hdlAuditText(e.Target)
	e.Result = hdlAuditText(e.Result)
	e.Error = hdlAuditText(e.Error)
	if len(e.Tags) > 0 {
		n := min(len(e.Tags), hdlMaxEntryTags)
		tags := make([]string, n)
		for i := range tags {
			tags[i] = hdlAuditText(e.Tags[i])
		}
		e.Tags = tags
	}
	return e
}

// Append marshals the entry and appends it. Rotation happens before the
// append that would overflow, under the same lock. When the rotation fails
// (a reader or a scanner holds the file open on Windows, an old rotation
// cannot be removed), the entry still goes to the current file and the
// returned error says what failed; the next append tries to rotate again.
func (a *auditLogger) Append(e auditEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	var rotErr error
	if st, err := os.Stat(a.path); err == nil && st.Size()+int64(len(line)) > int64(a.maxBytes) {
		rotErr = a.rotateLocked()
	}
	if err := hdlAppendLine(a.path, line); err != nil {
		return errors.Join(err, rotErr)
	}
	if rotErr != nil {
		return fmt.Errorf("entry kept in %s, rotation failed: %w", filepath.Base(a.path), rotErr)
	}
	return nil
}

// hdlAppendLine appends one line to path, creating it 0600.
func hdlAppendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func (a *auditLogger) hdlRename(oldPath, newPath string) error {
	if a.renameHook != nil {
		return a.renameHook(oldPath, newPath)
	}
	return os.Rename(oldPath, newPath)
}

func (a *auditLogger) hdlRemove(path string) error {
	if a.removeHook != nil {
		return a.removeHook(path)
	}
	return os.Remove(path)
}

// hdlAuditFile is one rotated audit file and its place in the rotation
// order: nano is the rotation stamp; seq is the "-<i>" collision suffix
// older builds added (0 otherwise), which sorts after the plain name.
type hdlAuditFile struct {
	path string
	nano int64
	seq  int64
}

// hdlRotatedLocked lists the rotated audit files, oldest first. Files whose
// name does not carry a rotation stamp are not the logger's and are left
// alone. Callers hold a.mu.
func (a *auditLogger) hdlRotatedLocked() ([]hdlAuditFile, error) {
	dir := filepath.Dir(a.path)
	prefix := strings.TrimSuffix(filepath.Base(a.path), ".jsonl") + "-"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []hdlAuditFile
	for _, ent := range ents {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		stem := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".jsonl")
		nano, seq, ok := hdlParseRotationStem(stem)
		if !ok {
			continue
		}
		out = append(out, hdlAuditFile{path: filepath.Join(dir, name), nano: nano, seq: seq})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].nano != out[j].nano {
			return out[i].nano < out[j].nano
		}
		return out[i].seq < out[j].seq
	})
	return out, nil
}

// hdlParseRotationStem reads "<unixnano>" or the legacy "<unixnano>-<i>".
func hdlParseRotationStem(stem string) (nano, seq int64, ok bool) {
	head, tail, legacy := strings.Cut(stem, "-")
	if !hdlDigits(head) || (legacy && !hdlDigits(tail)) {
		return 0, 0, false
	}
	nano, err := strconv.ParseInt(head, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if legacy {
		if seq, err = strconv.ParseInt(tail, 10, 64); err != nil {
			return 0, 0, false
		}
	}
	return nano, seq, true
}

// hdlDigits reports whether s is 1 to 19 ASCII digits.
func hdlDigits(s string) bool {
	if s == "" || len(s) > 19 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// rotateLocked renames the current file (called only when an overflow is
// already known) and trims old rotations. The stamp is strictly newer than
// every existing rotation, so the rotation order never depends on the clock
// moving forward or on a name collision.
func (a *auditLogger) rotateLocked() error {
	rotated, err := a.hdlRotatedLocked()
	if err != nil {
		return err
	}
	stamp := time.Now().UnixNano()
	if n := len(rotated); n > 0 && stamp <= rotated[n-1].nano {
		stamp = rotated[n-1].nano + 1
	}
	base := strings.TrimSuffix(a.path, ".jsonl")
	for {
		name := base + "-" + strconv.FormatInt(stamp, 10) + ".jsonl"
		_, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			if err := a.hdlRename(a.path, name); err != nil {
				return err
			}
			return a.trimLocked()
		}
		if err != nil {
			return err
		}
		stamp++
	}
}

// trimLocked keeps only the maxAuditRotations newest rotated files. Every
// removal is tried; the errors of those that failed are returned together.
func (a *auditLogger) trimLocked() error {
	rotated, err := a.hdlRotatedLocked()
	if err != nil {
		return err
	}
	if len(rotated) <= maxAuditRotations {
		return nil
	}
	var errs []error
	for _, old := range rotated[:len(rotated)-maxAuditRotations] {
		if err := a.hdlRemove(old.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// relayAuditMessage maps a relay transport error to a short audit message
// (names only). Hub errors arrive wrapped (ErrAgentNotFound carries the
// name), so they are matched with errors.Is.
func relayAuditMessage(err error) string {
	switch {
	case errors.Is(err, remote.ErrAgentOffline):
		return "offline"
	case errors.Is(err, remote.ErrAgentNotFound):
		return "machine not found"
	case errors.Is(err, remote.ErrAgentReadOnly):
		return "agent is read-only"
	case errors.Is(err, remote.ErrAgentNoHosts):
		return "hosts editing was not granted"
	case errors.Is(err, remote.ErrAgentNoDotfiles):
		return "dotfiles control was not granted"
	case errors.Is(err, remote.ErrAgentBusy):
		return "busy"
	case errors.Is(err, remote.ErrNotDelivered):
		return "the machine did not take the job in time"
	case errors.Is(err, remote.ErrRelayTimeout):
		return "agent did not answer in time"
	}
	return "relay failed"
}

// Paging (GET /api/v1/audit?before=). A cursor names a position as
// "<file id>.<line index>": the file id is a hash of the file's first line,
// which never changes (appends go to the end and rotation renames the whole
// file), so a cursor stays valid when the current file is rotated between
// two pages. A cursor whose file was trimmed away matches no file and is
// refused as expired.

// errHdlBadCursor is a before cursor that does not parse or names a file
// the log no longer holds.
var errHdlBadCursor = errors.New("invalid or expired cursor")

const hdlCursorIDLen = 16 // hex characters of the first-line hash

// hdlPage returns up to limit entries strictly older than the before cursor
// ("" starts at the newest entry), newest first, read from the current file
// and then the rotated files, and the cursor of the next older page ("" when
// nothing older is left). It runs under the logger's lock, so no rotation
// renames a file this read holds open (Windows refuses that).
func (a *auditLogger) hdlPage(before string, limit int) ([]auditEntry, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	files, err := a.hdlFilesNewestFirstLocked()
	if err != nil {
		return nil, "", err
	}
	start, startIdx := 0, -1
	if before != "" {
		id, idx, ok := hdlParseCursor(before)
		if !ok {
			return nil, "", errHdlBadCursor
		}
		found := false
		for i, f := range files {
			first, err := hdlFirstLine(f)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, "", err
			}
			if hdlFileID(first) == id {
				start, startIdx, found = i, idx, true
				break
			}
		}
		if !found {
			return nil, "", errHdlBadCursor
		}
	}
	out := []auditEntry{}
	var lastID string
	lastIdx := 0
	for i := start; i < len(files); i++ {
		lines, err := hdlReadLines(files[i])
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		end := len(lines)
		if i == start && startIdx >= 0 {
			if startIdx > len(lines) {
				return nil, "", errHdlBadCursor
			}
			end = startIdx
		}
		if end == 0 {
			continue
		}
		id := hdlFileID(lines[0])
		for j := end - 1; j >= 0; j-- {
			var e auditEntry
			if json.Unmarshal(lines[j], &e) != nil {
				continue // a line cut short by a crash; its neighbours still count
			}
			if len(out) == limit {
				// The page is full and an older entry exists.
				return out, lastID + "." + strconv.Itoa(lastIdx), nil
			}
			out = append(out, e)
			lastID, lastIdx = id, j
		}
	}
	return out, "", nil
}

// hdlFilesNewestFirstLocked lists the current file (when it exists) and the
// rotated files, newest first. Callers hold a.mu.
func (a *auditLogger) hdlFilesNewestFirstLocked() ([]string, error) {
	rotated, err := a.hdlRotatedLocked()
	if err != nil {
		return nil, err
	}
	var files []string
	if _, err := os.Stat(a.path); err == nil {
		files = append(files, a.path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for i := len(rotated) - 1; i >= 0; i-- {
		files = append(files, rotated[i].path)
	}
	return files, nil
}

// hdlParseCursor reads "<16 hex>.<line index>".
func hdlParseCursor(c string) (id string, idx int, ok bool) {
	id, n, found := strings.Cut(c, ".")
	if !found || len(id) != hdlCursorIDLen || len(n) > 9 || !hdlDigits(n) {
		return "", 0, false
	}
	for i := 0; i < len(id); i++ {
		if !(id[i] >= '0' && id[i] <= '9' || id[i] >= 'a' && id[i] <= 'f') {
			return "", 0, false
		}
	}
	idx, err := strconv.Atoi(n)
	if err != nil {
		return "", 0, false
	}
	return id, idx, true
}

// hdlFileID is the cursor id of a file: a hash of its first line.
func hdlFileID(firstLine []byte) string {
	sum := sha256.Sum256(firstLine)
	return hex.EncodeToString(sum[:])[:hdlCursorIDLen]
}

// hdlFirstLine returns the first line of path without its newline.
func hdlFirstLine(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return nil, err
	}
	return bytes.TrimSuffix(line, []byte{'\n'}), nil
}

// hdlReadLines returns the lines of path (without newlines; a final newline
// adds no empty line). Indexes are stable: lines are only ever appended.
func hdlReadLines(path string) ([][]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, nil
	}
	return bytes.Split(bytes.TrimSuffix(b, []byte{'\n'}), []byte{'\n'}), nil
}
