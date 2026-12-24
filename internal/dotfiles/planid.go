package dotfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Plan ids (admin panel phase E, section 4 of the design note). A plan id is
// stateless and deterministic: sha256, in lower-case hex, over a tagged,
// length-prefixed encoding of everything a link would act on (the packages
// --expect-plan precedent, re-implemented here: internal/dotfiles never
// imports internal/packages). Any change to its inputs changes it, so it
// needs no storage and has no expiry. It is computed only on the machine
// that links; everything else treats it as opaque text of this form.

// ErrPlanChanged is returned (wrapped) by Link with LinkOptions.ExpectPlan
// when the plan id of the current plan is another one. Nothing was written;
// the result holds the new plan and its id.
var ErrPlanChanged = errors.New("the plan changed")

// PlanIDLen is the length of a plan id: a sha256 in hex.
const PlanIDLen = 64

// ValidPlanID reports whether id has the form of a plan id: exactly 64
// lower-case hexadecimal digits. It says nothing about which plan it names.
func ValidPlanID(id string) bool {
	if len(id) != PlanIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// planIDVersion starts the encoding, so a later change of what it covers
// never gives an old id.
const planIDVersion = "envmgr-dotfiles-plan-v1"

// planIDInput is everything a plan id covers.
type planIDInput struct {
	goos     string // runtime.GOOS
	mode     string // "link" or "copy"
	repo     string // the repository as this machine resolved it (only hashed, never sent)
	home     string // the home folder, likewise
	head     string // git rev-parse --verify -q HEAD; "" when not a work tree, git is missing or there is no commit
	manifest string // sha256 (hex) of the raw bytes of .dotfiles.config.json
	entries  []planIDEntry
}

// planIDEntry is one planned entry, in plan order.
type planIDEntry struct {
	linkSrc, linkDest string   // the manifest's text
	linkOS            []string // the manifest's os list
	src, dest, real   string   // as resolved
	state, detail     string
	op                string // the dry-run Action.Op
	backsUp           bool   // something in the way is moved aside
	inWay             string // lstatSignature of the destination when it is moved aside or settled; "" otherwise
	source            string // copy mode: the source's fingerprint (or a marker); "" otherwise
	record            string // the canonical JSON of the entry's AppliedLink record, or "absent"
}

// computePlanID is the sha256 (hex) of the tagged, length-prefixed encoding
// of in: fields cannot shift into each other.
func computePlanID(in planIDInput) string {
	var e idEncoder
	e.str("v", planIDVersion)
	e.str("goos", in.goos)
	e.str("mode", in.mode)
	e.str("repo", in.repo)
	e.str("home", in.home)
	e.str("head", in.head)
	e.str("manifest", in.manifest)
	e.uvarint(uint64(len(in.entries)))
	for _, x := range in.entries {
		e.str("link-src", x.linkSrc)
		e.str("link-dest", x.linkDest)
		e.list("link-os", x.linkOS)
		e.str("src", x.src)
		e.str("dest", x.dest)
		e.str("real", x.real)
		e.str("state", x.state)
		e.str("detail", x.detail)
		e.str("op", x.op)
		e.boolean("backs-up", x.backsUp)
		e.str("in-way", x.inWay)
		e.str("source", x.source)
		e.str("record", x.record)
	}
	sum := sha256.Sum256(e.buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// idEncoder writes tagged, length-prefixed fields: a uvarint length before
// every tag and every value (and a count before a list).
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

// planID is the plan id of p for its dry-run actions acts (one per item, in
// order) in copy or link mode on goos. It covers the sha256 of the manifest
// bytes p was made from (Service.Plan keeps it; the file is not read again)
// and reads the repository's HEAD (hardened git, Service.planHead), the
// record of each entry, the destination of each entry that is moved aside
// or settled (Lstat, nothing is followed) and, in copy mode, the source of
// each entry that would be copied. It writes nothing but the empty hooks
// folder.
func (s Service) planID(ctx context.Context, p Plan, acts []Action, copyMode bool, goos string) (string, error) {
	if len(acts) != len(p.Items) {
		return "", fmt.Errorf("dotfiles: %d actions for %d planned entries", len(acts), len(p.Items))
	}
	if p.manifestSum == "" {
		return "", errors.New("dotfiles: the plan does not hold its manifest's checksum")
	}
	head, err := s.planHead(ctx, p.Repo)
	if err != nil {
		return "", err
	}
	in := planIDInput{goos: goos, mode: "link", repo: p.Repo, home: p.Home, head: head, manifest: p.manifestSum}
	if copyMode {
		in.mode = "copy"
	}
	for i, it := range p.Items {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		a := acts[i]
		x := planIDEntry{
			linkSrc: it.Link.Src, linkDest: it.Link.Dest, linkOS: it.Link.OS,
			src: it.Src, dest: it.Dest, real: it.Real,
			state: string(it.State), detail: it.Detail,
			op: a.Op, backsUp: a.Backup != "",
			record: "absent",
		}
		if x.backsUp || it.State == StateInterrupted {
			x.inWay = lstatSignature(it.Dest)
		}
		if copyMode && (a.Op == "would-copied" || a.Op == "would-complete") {
			x.source = copySource(p.Guard, it.Src)
		}
		if rec, ok := p.Applied.get(it.Dest); ok {
			b, err := json.Marshal(rec)
			if err != nil {
				return "", err
			}
			x.record = string(b)
		}
		in.entries = append(in.entries, x)
	}
	return computePlanID(in), nil
}

// lstatSignature is what is at p without following it: its kind, size,
// modification time in nanoseconds and, for a link or junction, its target;
// "absent" when nothing is there, "unreadable" when Lstat fails otherwise.
func lstatSignature(p string) string {
	fi, err := lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "absent"
	}
	if err != nil {
		return "unreadable"
	}
	sig := strconv.FormatUint(uint64(fi.Mode().Type()), 10) + " " + strconv.FormatInt(fi.Size(), 10) + " " + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		t, err := readlink(p)
		if err != nil {
			return sig + " ?"
		}
		sig += " -> " + t
	}
	return sig
}

// copySource is the fingerprint of what a copy of src would copy (src with
// its links resolved at the top, as copyTree does), after the checks a copy
// runs first (the source's links, that it exists and stays inside the
// repository, the links inside a copied folder); "refused" when one of them
// refuses, "unreadable" when the fingerprint fails.
func copySource(g Guard, src string) string {
	if g.checkLinks(src) != nil {
		return "refused"
	}
	if _, err := lstat(src); err != nil {
		return "refused"
	}
	if g.checkSrc(src) != nil || g.checkTree(src) != nil {
		return "refused"
	}
	root, err := finalPath(src)
	if err != nil {
		return "unreadable"
	}
	sum, err := fingerprint(root)
	if err != nil {
		return "unreadable"
	}
	return sum
}

// revParseArgs are git rev-parse's fixed arguments after the overrides and -C.
var revParseArgs = []string{"rev-parse", "--verify", "-q", "HEAD"}

// planHead is the full object id of the repository's HEAD for a plan id,
// read with one hardened `git rev-parse --verify -q HEAD` in the environment
// of this process, run as a process tree (runTree); "" when repo has no .git
// of its own (git does not run),
// git is missing or HEAD has no commit yet. Any other failure is an error:
// a plan id is never computed without the HEAD it should cover.
func (s Service) planHead(ctx context.Context, repo string) (string, error) {
	ok, err := hasGitDir(repo)
	if err != nil || !ok {
		return "", err
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", nil
	}
	hooks, err := noHooksDir(s.Store.Dir, repo)
	if err != nil {
		return "", err
	}
	args := append(hardenArgs(hooks), "-C", repo)
	cmd := exec.CommandContext(ctx, "git", append(args, revParseArgs...)...)
	cmd.Env = hardenEnv(gitEnviron(GitOptions{}), repo)
	out := &limitedBuffer{max: 256}
	errOut := &limitedBuffer{max: 512}
	cmd.Stdout = out
	cmd.Stderr = errOut
	cmd.WaitDelay = gitWaitDelay
	err = runTree(ctx, cmd)
	v := strings.TrimSpace(out.String())
	var exit *exec.ExitError
	switch {
	case err == nil && isObjectID(v):
		return v, nil
	case err == nil:
		return "", &kindError{ErrGitFailed, errors.New("git rev-parse: unexpected output")}
	case errors.As(err, &exit) && exit.ExitCode() == 1 && v == "" && ctx.Err() == nil:
		return "", nil // HEAD has no commit yet (-q: quiet, exit status 1)
	}
	return "", gitRunError(ctx, "rev-parse", withStderr(err, errOut))
}
