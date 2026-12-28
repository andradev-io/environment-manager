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

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Audit log (phase C4, D12): one JSON object per line in
// <parentDir>/audit.jsonl, append-only, 0600, never a variable VALUE —
// entries carry names (machine, op, profile, variable, tags, group, target),
// who made the change (the admin username or "token:<name>") and the result.
// Rotation: before an append that would push the file past maxBytes, the
// file is renamed audit-<unixnano>.jsonl and only the newest rotations are
// kept alongside the current file. A failed rotation never costs the entry:
// it is appended to the current file and the next append tries again. An
// old rotation that could not be removed is tried again on every later
// append until the removal works.

const (
	maxAuditBytes     = 1 << 20 // 1 MiB
	maxAuditRotations = 4
	// hdlAuditTextMax bounds every text field of an audit entry (D12), so a
	// request or a child can never write a line large enough to rotate the
	// history away, and the panel never renders a wall of text.
	hdlAuditTextMax = 256
	// hdlAnswerTextMax bounds the error text of a 400 answer that is never
	// audited. It is longer than hdlAuditTextMax so a validation error that
	// names every valid choice (the unknown webhook event error lists all of
	// webhooks.Events) reaches the caller whole, and still bounded because
	// the text echoes the request.
	hdlAnswerTextMax = 1024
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
	// App and Env name the config-server target of profiles.source-attach
	// (phase G; Target holds its normalized server URL).
	App string `json:"app,omitempty"`
	Env string `json:"env,omitempty"`
	// Server is the URL of a config server saved or deleted in the panel
	// (Target is its name).
	Server string `json:"server,omitempty"`
	// Role and Grants are what an invite made in the panel gives (Target is
	// the machine name it is for).
	Role   string   `json:"role,omitempty"`
	Grants []string `json:"grants,omitempty"`
	Result string   `json:"result"`
	Error  string   `json:"error,omitempty"`
}

// auditLogger appends JSON lines under a mutex. maxBytes is the rotation
// threshold, overridable in tests; statHook, renameHook and removeHook
// replace os.Stat (the size check before an append), os.Rename and
// os.Remove in tests that make a rotation fail. trimDue is set by a
// rotation and cleared once the rotations past maxAuditRotations are
// removed, so a removal that failed is tried again on the next append.
type auditLogger struct {
	path       string
	maxBytes   int
	mu         sync.Mutex
	trimDue    bool
	statHook   func(path string) (os.FileInfo, error)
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
		// Every handler path names its caller (hdlAudit); this only keeps an
		// entry written without one readable, as before phase G.
		e.Who = admin.DefaultUsername
	}
	if err := auditFor(h.parentDir).Append(hdlBoundEntry(e)); err != nil {
		h.log.Printf("audit: %v", err)
	}
}

// hdlAudit records e as made by the request's caller: the session's
// username, or "token:<name>" for an API token (requestActor).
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
	return hdlBoundText(s, hdlAuditTextMax)
}

// hdlAnswerText is hdlAuditText with the hdlAnswerTextMax bound, for the
// error text of a 400 answer that is never audited.
func hdlAnswerText(s string) string {
	return hdlBoundText(s, hdlAnswerTextMax)
}

// hdlBoundText replaces control and format characters with spaces and cuts
// the text to max bytes on a rune boundary, ending in "..." when cut.
func hdlBoundText(s string, max int) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	if len(clean) <= max {
		return clean
	}
	cut := max - len("...")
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
	e.App = hdlAuditText(e.App)
	e.Env = hdlAuditText(e.Env)
	e.Server = hdlAuditText(e.Server)
	e.Result = hdlAuditText(e.Result)
	e.Error = hdlAuditText(e.Error)
	e.Role = hdlAuditText(e.Role)
	e.Tags = hdlBoundList(e.Tags)
	e.Grants = hdlBoundList(e.Grants)
	return e
}

// hdlBoundList bounds a list field of an entry: its length and each text.
func hdlBoundList(list []string) []string {
	if len(list) == 0 {
		return list
	}
	out := make([]string, min(len(list), hdlMaxEntryTags))
	for i := range out {
		out[i] = hdlAuditText(list[i])
	}
	return out
}

// Append marshals the entry and appends it. Rotation happens before the
// append that would overflow, under the same lock. When the rotation fails
// (the size check fails, or a reader or a scanner holds the file open on
// Windows), the entry still goes to the current file and the next append
// tries to rotate again. When the file rotated but an old rotation could not
// be removed, the next appends try the removal again until it works. The
// returned error says what failed, on one line (record logs it).
func (a *auditLogger) Append(e auditEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	rotErr := a.rotateIfFullLocked(int64(len(line)))
	var trimErr error
	if a.trimDue {
		if trimErr = a.trimLocked(); trimErr == nil {
			a.trimDue = false
		}
	}
	return hdlAppendResult(filepath.Base(a.path), hdlAppendLine(a.path, line), rotErr, trimErr)
}

// rotateIfFullLocked rotates the current file when n more bytes would push
// it past maxBytes, and marks the trim due. A missing file needs no
// rotation; a size check that fails otherwise is a failed rotation.
func (a *auditLogger) rotateIfFullLocked(n int64) error {
	st, err := a.hdlStat(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Size()+n <= int64(a.maxBytes) {
		return nil
	}
	if err := a.rotateLocked(); err != nil {
		return err
	}
	a.trimDue = true
	return nil
}

// hdlAppendResult is what one append reports: nil when nothing failed, else
// every failure in one error on one line (errors.Join would split the log
// entry over several): the append itself, the rotation before it (after
// which the entry stays in the current file, whose base name is name) and
// the removal of old rotations.
func hdlAppendResult(name string, appendErr, rotErr, trimErr error) error {
	var errs hdlLineErrors
	switch {
	case appendErr != nil:
		errs = append(errs, appendErr)
		if rotErr != nil {
			errs = append(errs, fmt.Errorf("rotation failed: %w", rotErr))
		}
	case rotErr != nil:
		errs = append(errs, fmt.Errorf("entry kept in %s, rotation failed: %w", name, rotErr))
	}
	if trimErr != nil {
		errs = append(errs, fmt.Errorf("old rotated audit files could not be removed (tried again on the next append): %w", trimErr))
	}
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	}
	return errs
}

// hdlLineErrors joins errors on one line, separated by "; ".
type hdlLineErrors []error

func (es hdlLineErrors) Error() string {
	msgs := make([]string, len(es))
	for i, e := range es {
		msgs[i] = e.Error()
	}
	return strings.Join(msgs, "; ")
}

func (es hdlLineErrors) Unwrap() []error { return es }

// hdlAppendLine appends one line to path, creating it 0600. When the file
// does not end in a newline (a crash or a full disk cut its last entry
// short), the line starts with one: the entry is never glued onto the
// fragment, which stays a line of its own that paging skips. Line indexes
// do not move, so cursors stay valid.
func hdlAppendLine(path string, line []byte) error {
	if hdlEndsMidLine(path) {
		line = append([]byte{'\n'}, line...)
	}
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

// hdlEndsMidLine reports whether path is a file that is not empty and whose
// last byte is not a newline. A file it cannot read counts as ending in one,
// so the append goes ahead as it always did.
func hdlEndsMidLine(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return false
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
		return false
	}
	return last[0] != '\n'
}

func (a *auditLogger) hdlStat(path string) (os.FileInfo, error) {
	if a.statHook != nil {
		return a.statHook(path)
	}
	return os.Stat(path)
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

// hdlRotationStemLen is the width of a rotation stamp: 19 digits, the width
// of a UnixNano stamp (rotateLocked zero-pads it). A shorter or longer stem,
// such as the date of an admin's backup copy (audit-20261209.jsonl), is not
// a rotation: it is never paged as history nor trimmed.
const hdlRotationStemLen = 19

// hdlParseRotationStem reads "<unixnano>" or the legacy "<unixnano>-<i>",
// where <unixnano> is exactly hdlRotationStemLen digits and <i> 1 to 19.
func hdlParseRotationStem(stem string) (nano, seq int64, ok bool) {
	head, tail, legacy := strings.Cut(stem, "-")
	if len(head) != hdlRotationStemLen || !hdlDigits(head) || (legacy && !hdlDigits(tail)) {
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
// already known); the caller trims old rotations. The stamp is strictly
// newer than every existing rotation, so the rotation order never depends on
// the clock moving forward or on a name collision.
func (a *auditLogger) rotateLocked() error {
	rotated, err := a.hdlRotatedLocked()
	if err != nil {
		return err
	}
	// A clock before 1970 gives a negative stamp, which the stem rule
	// refuses: clamp it to 0, and zero-pad every stamp to 19 digits.
	stamp := max(time.Now().UnixNano(), 0)
	if n := len(rotated); n > 0 && stamp <= rotated[n-1].nano {
		stamp = rotated[n-1].nano + 1
	}
	base := strings.TrimSuffix(a.path, ".jsonl")
	for {
		name := fmt.Sprintf("%s-%019d.jsonl", base, stamp)
		_, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return a.hdlRename(a.path, name)
		}
		if err != nil {
			return err
		}
		stamp++
	}
}

// trimLocked removes the oldest rotated files until maxAuditRotations are
// left, oldest first, and stops at the first removal that fails: a newer
// file is never removed while an older one stays, so the kept rotations are
// always the newest ones, with no gap (hdlCursorFile relies on that).
func (a *auditLogger) trimLocked() error {
	rotated, err := a.hdlRotatedLocked()
	if err != nil {
		return err
	}
	for i := 0; i < len(rotated)-maxAuditRotations; i++ {
		if err := a.hdlRemove(rotated[i].path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// relayAuditMessage maps a relay transport error to a short audit message
// (names only). Hub errors arrive wrapped (ErrAgentNotFound carries the
// name), so they are matched with errors.Is.
//
// The hub's own refusals of package request operations
// (remote.PackagesErrorCode: request_open, drafts_full, invalid_answer and
// the others) are audited with their fixed texts.
func relayAuditMessage(err error) string {
	if code := remote.PackagesErrorCode(err); code != "" {
		// The code's fixed text, never err.Error(): a wrapping error may
		// add words of its own.
		return packagesCodeFailure(code).msg
	}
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
	case errors.Is(err, remote.ErrAgentNoPackages):
		return "packages requests were not granted"
	case errors.Is(err, remote.ErrAgentNoConfig):
		return "config-server sources were not granted"
	case errors.Is(err, remote.ErrPackagesRequestNotFound):
		return "package request not found"
	case errors.Is(err, remote.ErrAgentBusy):
		return "busy"
	case errors.Is(err, remote.ErrNotDelivered):
		return "the machine did not take the job in time"
	case errors.Is(err, remote.ErrRelayNoAnswer):
		return "no answer; the change may have been applied"
	case errors.Is(err, remote.ErrRelayTimeout):
		return "agent did not answer in time"
	}
	return "relay failed"
}

// Paging (GET /api/v1/audit?before=). A cursor names a position as
// "<file id>.<line index>.<anchor>". The anchor names the file by its place
// in the rotation set: "r<stem>" is the rotated file audit-<stem>.jsonl;
// "c<stem>" is the current file that followed the rotation to
// audit-<stem>.jsonl, and "c" the current file while no rotated file exists.
// Rotation renames the current file without changing that place, so once
// the file a "c" anchor named has rotated, the anchor still finds it:
// "c<stem>" is the next rotated file after audit-<stem>.jsonl, and "c" is
// the oldest rotated file as long as fewer than maxAuditRotations exist
// (trimming has then never removed one). The file id, a hash of the file's
// first line, must match as well; the first line never changes (appends go
// to the end and rotation renames the whole file). The id alone does not
// name a file: two files start with the same line when identical entries
// are written in the same second around two rotations. A cursor whose file
// was trimmed away, or may have been, is refused as expired, and so is the
// older "<file id>.<line index>" form: a cursor is a short-lived paging
// token, and a client whose cursor is refused starts again from the newest
// page.

// errHdlBadCursor is a before cursor that does not parse or names a file
// the log no longer holds.
var errHdlBadCursor = errors.New("invalid or expired cursor")

const hdlCursorIDLen = 16 // hex characters of the first-line hash

// hdlPageFile is one audit file in paging order and the anchor that names it
// in a cursor.
type hdlPageFile struct {
	path   string
	anchor string
}

// hdlCursor is a parsed before cursor.
type hdlCursor struct {
	id     string // hdlFileID of the file's first line
	idx    int    // line index of the last entry served
	anchor string // the file's place in the rotation set
}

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
		c, ok := hdlParseCursor(before)
		if !ok {
			return nil, "", errHdlBadCursor
		}
		i, ok := hdlCursorFile(files, c.anchor)
		if !ok {
			return nil, "", errHdlBadCursor
		}
		first, err := hdlFirstLine(files[i].path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", errHdlBadCursor
		}
		if err != nil {
			return nil, "", err
		}
		if hdlFileID(first) != c.id {
			return nil, "", errHdlBadCursor
		}
		start, startIdx = i, c.idx
	}
	out := []auditEntry{}
	var lastID, lastAnchor string
	lastIdx := 0
	for i := start; i < len(files); i++ {
		lines, err := hdlReadLines(files[i].path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		end := len(lines)
		if i == start && startIdx >= 0 {
			// The cursor names the last entry it served: a line of this
			// file. An index at or past the end was never handed out.
			if startIdx >= len(lines) {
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
				// A line cut short by a crash or a full disk; its neighbours
				// still count (the next append started a new line).
				continue
			}
			if len(out) == limit {
				// The page is full and an older entry exists.
				return out, lastID + "." + strconv.Itoa(lastIdx) + "." + lastAnchor, nil
			}
			out = append(out, e)
			lastID, lastIdx, lastAnchor = id, j, files[i].anchor
		}
	}
	return out, "", nil
}

// hdlFilesNewestFirstLocked lists the current file (when it exists) and the
// rotated files, newest first, each with the anchor that names it in a
// cursor. Callers hold a.mu.
func (a *auditLogger) hdlFilesNewestFirstLocked() ([]hdlPageFile, error) {
	rotated, err := a.hdlRotatedLocked()
	if err != nil {
		return nil, err
	}
	var files []hdlPageFile
	if _, err := os.Stat(a.path); err == nil {
		anchor := "c"
		if n := len(rotated); n > 0 {
			anchor += a.hdlRotationStem(rotated[n-1].path)
		}
		files = append(files, hdlPageFile{path: a.path, anchor: anchor})
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for i := len(rotated) - 1; i >= 0; i-- {
		files = append(files, hdlPageFile{path: rotated[i].path, anchor: "r" + a.hdlRotationStem(rotated[i].path)})
	}
	return files, nil
}

// hdlRotationStem returns the stem of a rotated file: "<stem>" of
// audit-<stem>.jsonl, exactly as named on disk.
func (a *auditLogger) hdlRotationStem(path string) string {
	prefix := strings.TrimSuffix(filepath.Base(a.path), ".jsonl") + "-"
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), prefix), ".jsonl")
}

// hdlCursorFile returns the index in files (newest first, as listed by
// hdlFilesNewestFirstLocked) of the file a cursor anchor names, or false when
// that file is gone or may be.
func hdlCursorFile(files []hdlPageFile, anchor string) (int, bool) {
	for i, f := range files {
		if f.anchor == anchor {
			return i, true
		}
	}
	// Not found as named: a "c" anchor's file was current then and has
	// rotated since.
	stem, ok := strings.CutPrefix(anchor, "c")
	if !ok {
		return 0, false
	}
	if stem != "" {
		// The rotation after audit-<stem>.jsonl renamed it: it is the next
		// newer file. Trimming removes the oldest file first and stops at a
		// removal that fails, so that file is never gone while
		// audit-<stem>.jsonl stays. (When audit-<stem>.jsonl is the newest
		// rotated file, the current file carries the anchor and matched
		// above, so the file before it in this list is a rotated one.)
		for i, f := range files {
			if f.anchor == "r"+stem {
				return i - 1, i > 0
			}
		}
		return 0, false
	}
	// "c": no rotated file existed, so the file is the oldest one unless
	// trimming may have removed it. Trimming removes files only once more
	// than maxAuditRotations exist, and leaves that many behind.
	rotated := 0
	for _, f := range files {
		if strings.HasPrefix(f.anchor, "r") {
			rotated++
		}
	}
	if rotated == 0 || rotated >= maxAuditRotations {
		return 0, false
	}
	return len(files) - 1, true
}

// hdlParseCursor reads "<16 hex>.<line index>.<anchor>".
func hdlParseCursor(s string) (hdlCursor, bool) {
	id, rest, ok := strings.Cut(s, ".")
	if !ok {
		return hdlCursor{}, false
	}
	n, anchor, ok := strings.Cut(rest, ".")
	if !ok || len(id) != hdlCursorIDLen || len(n) > 9 || !hdlDigits(n) || !hdlValidAnchor(anchor) {
		return hdlCursor{}, false
	}
	for i := 0; i < len(id); i++ {
		if !(id[i] >= '0' && id[i] <= '9' || id[i] >= 'a' && id[i] <= 'f') {
			return hdlCursor{}, false
		}
	}
	idx, err := strconv.Atoi(n)
	if err != nil {
		return hdlCursor{}, false
	}
	return hdlCursor{id: id, idx: idx, anchor: anchor}, true
}

// hdlValidAnchor reports whether s is "c", "c<stem>" or "r<stem>", where
// stem is a rotation stem: "<unixnano>" or the legacy "<unixnano>-<i>".
func hdlValidAnchor(s string) bool {
	if s == "c" {
		return true
	}
	if len(s) < 2 || (s[0] != 'c' && s[0] != 'r') {
		return false
	}
	_, _, ok := hdlParseRotationStem(s[1:])
	return ok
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
