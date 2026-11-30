package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"

	"github.com/andradev-io/environment-manager/internal/packages/plan"
)

// StepKind is what a step does.
type StepKind int

// Step kinds.
const (
	// StepInstall runs one package's install command.
	StepInstall StepKind = iota + 1
	// StepSudoValidate is "sudo -v" before the first elevated step of an
	// attended run: sudo asks for the password itself, once.
	StepSudoValidate
	// StepRefresh is "apt-get update" (--refresh), the first elevated step.
	StepRefresh
	// StepSudoDrop is "sudo -k" after the last elevated step: it drops
	// sudo's cached credential before anything unelevated runs.
	StepSudoDrop
)

func (k StepKind) String() string {
	switch k {
	case StepInstall:
		return "install"
	case StepSudoValidate:
		return "sudo-validate"
	case StepRefresh:
		return "refresh"
	case StepSudoDrop:
		return "sudo-drop"
	}
	return "unknown"
}

// MarshalText is the kind's name.
func (k StepKind) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// Step is one program envmgr will start, as shown before it runs. A Step a
// caller holds is a copy: changing it changes nothing that runs.
type Step struct {
	Kind StepKind
	// Entry is the package (StepInstall only; zero for the sudo and refresh
	// steps).
	Entry plan.Entry
	// Action is what the step runs; every kind of step is a command action
	// (sudo and apt-get update included), so that ID encodes it the same way.
	Action plan.Action
	// Argv is the exact command line: Argv[0] is the absolute program, sudo
	// and its options included.
	Argv []string
	// Env holds only the variables the driver adds (NAME=value); the program
	// gets the cleaned environment besides them (programs run through sudo
	// or as root: a fixed PATH and TERM only).
	Env []string
	// Elevated: it runs as root or administrator (through sudo, as root, or
	// from an elevated Windows terminal).
	Elevated bool
	// Sudo: it runs through sudo.
	Sudo bool
	// Marker is shown with the command line: "runs as administrator" (an
	// elevated Windows terminal), "runs as root" (envmgr is root), else "".
	Marker string
	// Notes are envmgr's fixed texts for the command.
	Notes []string
}

// Line is the step's command line for reading (preview, --plan, report):
// the driver's variables, every argument (quoted when needed, Go-quoted when
// not safe for a terminal) and the marker.
func (s Step) Line() string { return displayLine(s.Env, s.Argv, s.Marker) }

// idVersion starts the encoding, so a later change of it never gives an old
// id.
const idVersion = "envmgr-install-v1"

// computeID is the sha256 (hex) over a length-prefixed encoding of what the
// run depends on: the machine's privilege, the trust of the plan (file,
// hash, origin, catalog, review), the run options that change behaviour, and
// every step in order with its kind, entry, action (plan.Action.Canonical),
// argv, the driver's variables and elevation. It is "" when an action cannot
// be fully encoded (that never matches an expected id).
func computeID(h idHeader, steps []Step) string {
	var e idEncoder
	e.str("v", idVersion)
	e.str("os", h.OS)
	e.boolean("root", h.Root)
	e.str("sudo-user", h.SudoUser)
	e.boolean("elevated", h.Elevated)
	e.boolean("wsl", h.WSL)
	e.boolean("third-party", h.ThirdParty)
	e.boolean("local-catalog", h.LocalCatalog)
	e.boolean("repo-file", h.RepoFile)
	e.boolean("content", h.Content)
	e.str("file", h.FilePath)
	e.str("hash", h.FileHash)
	e.str("origin-kind", h.OriginKind)
	e.str("origin-ref", h.OriginRef)
	e.str("catalog", h.CatalogID)
	e.str("revision", strconv.FormatInt(h.CatalogRevision, 10))
	e.boolean("unattended", h.Unattended)
	e.boolean("ask", h.Ask)
	e.boolean("accept-agreements", h.AcceptAgreements)
	e.boolean("accept-repo-keys", h.AcceptRepoKeys)
	e.boolean("allow-elevated", h.AllowElevated)
	e.boolean("refresh", h.Refresh)
	e.uvarint(uint64(len(steps)))
	for _, s := range steps {
		c, err := s.Action.Canonical()
		if err != nil {
			return ""
		}
		e.str("kind", s.Kind.String())
		e.str("entry", s.Entry.Name)
		e.str("manager", string(s.Entry.Manager))
		e.str("id", s.Entry.ID)
		e.str("bucket", s.Entry.Bucket)
		e.bytes("action", c)
		e.list("argv", s.Argv)
		e.list("env", s.Env)
		e.boolean("step-elevated", s.Elevated)
		e.boolean("step-sudo", s.Sudo)
		e.str("marker", s.Marker)
		e.list("notes", s.Notes)
	}
	sum := sha256.Sum256(e.buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// idHeader is what the id covers besides the steps.
type idHeader struct {
	OS, SudoUser             string
	Root, Elevated, WSL      bool
	ThirdParty, LocalCatalog bool
	RepoFile, Content        bool
	FilePath, FileHash       string
	OriginKind, OriginRef    string
	CatalogID                string
	CatalogRevision          int64
	Unattended, Ask          bool
	AcceptAgreements         bool
	AcceptRepoKeys           bool
	AllowElevated, Refresh   bool
}

type idEncoder struct{ buf bytes.Buffer }

func (e *idEncoder) uvarint(n uint64) {
	var b [binary.MaxVarintLen64]byte
	e.buf.Write(b[:binary.PutUvarint(b[:], n)])
}

func (e *idEncoder) bytes(tag string, v []byte) {
	e.uvarint(uint64(len(tag)))
	e.buf.WriteString(tag)
	e.uvarint(uint64(len(v)))
	e.buf.Write(v)
}

func (e *idEncoder) str(tag, v string) { e.bytes(tag, []byte(v)) }

func (e *idEncoder) list(tag string, v []string) {
	e.uvarint(uint64(len(tag)))
	e.buf.WriteString(tag)
	e.uvarint(uint64(len(v)))
	for _, s := range v {
		e.uvarint(uint64(len(s)))
		e.buf.WriteString(s)
	}
}

func (e *idEncoder) boolean(tag string, v bool) {
	b := []byte{0}
	if v {
		b[0] = 1
	}
	e.bytes(tag, b)
}

// checkIDText refuses an --expect-plan value that is not an id.
func checkIDText(id string) error {
	if !isHex64(id) {
		return fmt.Errorf("--expect-plan %s is not a plan id (64 lower-case hex digits from install --plan)", quoteShort(id))
	}
	return nil
}

func quoteShort(s string) string {
	if len(s) > 80 {
		return strconv.Quote(s[:80]) + "..."
	}
	return strconv.Quote(s)
}
