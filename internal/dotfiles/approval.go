package dotfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// approvalVersion is the schema of dotfiles-approved.json.
const approvalVersion = 1

// maxApprovalSize bounds what is read of dotfiles-approved.json.
const maxApprovalSize = 4 << 20

// ApprovedLink is one manifest entry as approved: the destination as the
// manifest writes it, the source (slashes, cleaned) and the sorted os and
// requires lists. The manifest has no link mode (symlink or copy is chosen by
// --copy), so none is kept.
type ApprovedLink struct {
	Dest     string   `json:"dest"`
	Src      string   `json:"src"`
	OS       []string `json:"os,omitempty"`
	Requires []string `json:"requires,omitempty"`
}

// Approval is what the user approved of a repository's links
// (dotfiles-approved.json). Hash is LinksHash of Links.
type Approval struct {
	Version int            `json:"version"`
	Repo    string         `json:"repo"`
	Hash    string         `json:"hash"`
	Links   []ApprovedLink `json:"links"`
}

// canonical is l as it is approved and hashed.
func canonical(l Link) ApprovedLink {
	c := ApprovedLink{Dest: l.Dest, Src: path.Clean(strings.ReplaceAll(l.Src, `\`, "/"))}
	if len(l.OS) > 0 {
		c.OS = append([]string(nil), l.OS...)
		sort.Strings(c.OS)
	}
	if len(l.Requires) > 0 {
		c.Requires = append([]string(nil), l.Requires...)
		sort.Strings(c.Requires)
	}
	return c
}

// key identifies an approved entry exactly (every field).
func (a ApprovedLink) key() string {
	b, _ := json.Marshal(a)
	return string(b)
}

// sortLinks sorts entries by key, so order in the manifest does not count.
func sortLinks(ls []ApprovedLink) []ApprovedLink {
	out := append([]ApprovedLink(nil), ls...)
	sort.Slice(out, func(i, j int) bool { return out[i].key() < out[j].key() })
	return out
}

// LinksHash is "sha256:<hex>" of the entries in canonical order; the order of
// the manifest's entries does not change it.
func LinksHash(ls []ApprovedLink) string {
	b, _ := json.Marshal(sortLinks(ls))
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ManifestHash is LinksHash of the manifest's entries.
func ManifestHash(m Manifest) string { return LinksHash(canonicalAll(m.Links)) }

func canonicalAll(ls []Link) []ApprovedLink {
	out := make([]ApprovedLink, 0, len(ls))
	for _, l := range ls {
		out = append(out, canonical(l))
	}
	return out
}

func (s Store) approvalPath() string { return filepath.Join(s.Dir, "dotfiles-approved.json") }

// ErrApprovalDamaged is returned (wrapped) when dotfiles-approved.json cannot
// be used: not one JSON object of the known schema, unknown fields, another
// version, or a hash that does not match its entries.
var ErrApprovalDamaged = errors.New("the dotfiles approval record cannot be used")

// LoadApproval reads dotfiles-approved.json; ok is false when there is none.
// It is read strictly (see ErrApprovalDamaged): a damaged record stops the
// command instead of counting as no approval or as everything approved.
func (s Store) LoadApproval() (a Approval, ok bool, err error) {
	p := s.approvalPath()
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return Approval{}, false, nil
	}
	if err != nil {
		return Approval{}, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxApprovalSize+1))
	if err != nil {
		return Approval{}, false, err
	}
	damaged := func(why string) error {
		return fmt.Errorf("%w (%s: %s); delete it to review every link again", ErrApprovalDamaged, p, why)
	}
	if len(b) > maxApprovalSize {
		return Approval{}, false, damaged("too large")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return Approval{}, false, damaged(err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Approval{}, false, damaged("data after the record")
	}
	switch {
	case a.Version != approvalVersion:
		return Approval{}, false, damaged(fmt.Sprintf("version %d, this envmgr knows %d", a.Version, approvalVersion))
	case a.Repo == "" || !filepath.IsAbs(a.Repo):
		return Approval{}, false, damaged("no absolute repository path")
	case a.Hash != LinksHash(a.Links):
		return Approval{}, false, damaged("the hash does not match the entries")
	}
	return a, true, nil
}

// SaveApproval replaces dotfiles-approved.json (Hash and Version are set).
func (s Store) SaveApproval(a Approval) error {
	a.Version = approvalVersion
	a.Links = sortLinks(a.Links)
	if a.Links == nil {
		a.Links = []ApprovedLink{}
	}
	a.Hash = LinksHash(a.Links)
	return writeJSON(s.approvalPath(), a)
}

// approvalOf works out which entries of the manifest are approved: those of
// the approval record when it is for this repository; with no record for it
// (state of an older envmgr, or another repository), the entries envmgr has
// already linked from this repository (same destination and source in the
// link record, nothing interrupted): the user linked those before.
func approvalOf(rec Approval, ok bool, repo string, items []Item, applied Applied) (approved []ApprovedLink, recorded bool) {
	if ok && samePath(rec.Repo, repo) {
		return rec.Links, true
	}
	for _, it := range items {
		if !filepath.IsAbs(it.Dest) {
			continue
		}
		if l, found := applied.get(it.Dest); found && l.Intent == nil && samePath(l.Src, it.Src) {
			approved = append(approved, canonical(it.Link))
		}
	}
	return approved, false
}

// markApproved sets Item.Approved for the entries in approved.
func markApproved(items []Item, approved []ApprovedLink) {
	set := map[string]bool{}
	for _, a := range approved {
		set[a.key()] = true
	}
	for i := range items {
		items[i].Approved = set[canonical(items[i].Link).key()]
	}
}

// ChangeKind is how an entry differs from what was approved.
type ChangeKind string

const (
	ChangeAdded   ChangeKind = "added"   // a destination not approved before
	ChangeChanged ChangeKind = "changed" // an approved destination with another source, os or requires
	ChangeRemoved ChangeKind = "removed" // an approved entry no longer in the manifest (envmgr does not unlink it)
)

// Change is one entry of a Review: destinations and sources only, never
// what the files hold.
type Change struct {
	Kind      ChangeKind
	Link      ApprovedLink  // the entry now (removed: the approved one)
	Was       *ApprovedLink // changed: the approved entry
	Path      string        // the expanded destination ("" when unknown)
	Sensitive bool          // added or changed, and its destination is sensitive
}

// Review is how a repository's links differ from what the user approved.
type Review struct {
	Repo    string
	Hash    string   // ManifestHash of the links reviewed
	First   bool     // nothing of this repository was approved before
	Changes []Change // empty: nothing to approve
	Plan    Plan
}

// Sensitive are the added or changed entries with a sensitive destination.
func (r Review) Sensitive() []Change {
	var out []Change
	for _, c := range r.Changes {
		if c.Sensitive {
			out = append(out, c)
		}
	}
	return out
}

// Review compares the repository's links (dir, else the registered one) with
// what was approved. It writes nothing and takes no lock.
func (s Service) Review(dir string) (Review, error) {
	p, err := s.Plan(dir)
	if err != nil {
		return Review{Plan: p}, err
	}
	return reviewOf(p), nil
}

func reviewOf(p Plan) Review {
	r := Review{Repo: p.Repo, Hash: p.Hash, First: !p.approvalRecorded && len(p.approved) == 0, Plan: p}
	prev := map[string]ApprovedLink{}
	for _, a := range p.approved {
		prev[destID(a.Dest)] = a
	}
	cur := map[string]bool{}
	for _, it := range p.Items {
		c := canonical(it.Link)
		cur[destID(c.Dest)] = true
		if it.Approved {
			continue
		}
		ch := Change{Kind: ChangeAdded, Link: c, Sensitive: it.Sensitive}
		if filepath.IsAbs(it.Dest) {
			ch.Path = it.Dest
		}
		if was, ok := prev[destID(c.Dest)]; ok {
			was := was
			ch.Kind, ch.Was = ChangeChanged, &was
		}
		r.Changes = append(r.Changes, ch)
	}
	for _, a := range sortLinks(p.approved) {
		if !cur[destID(a.Dest)] {
			r.Changes = append(r.Changes, Change{Kind: ChangeRemoved, Link: a})
		}
	}
	return r
}

// destID compares destinations as the manifest writes them.
func destID(d string) string { return strings.TrimSpace(d) }

// Errors of Decide and LinkReviewed. Each means nothing was linked.
var (
	// ErrApprovalNeeded: the links changed and there is nobody to ask and no --yes.
	ErrApprovalNeeded = errors.New("the links in the dotfiles manifest changed since they were last approved (listed above); nothing was linked. Run the command in a terminal to review them, or pass --yes to approve them (with --allow-sensitive when one is marked sensitive)")
	// ErrSensitiveNotAllowed: a sensitive destination without --allow-sensitive.
	ErrSensitiveNotAllowed = errors.New("the changed links include sensitive destinations (marked above), which can run code or hold credentials; nothing was linked. Check them in the repository, then run again with --allow-sensitive (it still asks, or needs --yes without a terminal)")
	// ErrDeclined: the person said no.
	ErrDeclined = errors.New("not approved; nothing was linked")
	// ErrManifestChanged: the manifest changed between the review and the link.
	ErrManifestChanged = errors.New("the dotfiles manifest changed after it was reviewed; nothing was linked. Run the command again to review the new links")
)

// Consent is how a change of the links may be approved.
type Consent struct {
	Yes            bool // approve without asking (--yes)
	AllowSensitive bool // sensitive destinations may be approved (--allow-sensitive)
	// Confirm asks a person (the review was already written); nil: nobody to ask.
	Confirm func(Review) (bool, error)
}

// Decide returns nil when the review may be linked: nothing changed, or the
// change is approved by c. A sensitive destination needs AllowSensitive and
// then still Yes or a person's yes.
func (r Review) Decide(c Consent) error {
	if len(r.Changes) == 0 {
		return nil
	}
	if len(r.Sensitive()) > 0 && !c.AllowSensitive {
		return ErrSensitiveNotAllowed
	}
	if c.Yes {
		return nil
	}
	if c.Confirm == nil {
		return ErrApprovalNeeded
	}
	ok, err := c.Confirm(r)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDeclined
	}
	return nil
}

// LinkReviewed is Link behind the manifest gate (`dotfiles pull`, `clone
// --link`): when the links differ from what was approved, the review is
// written to out and c decides; refused, nothing is linked and the error is
// one of Decide's (or ErrManifestChanged when the manifest changed between
// the review and the link). When the run completes, the entries linked (and
// those in place or skipped) are recorded as approved; a failed entry is not.
func (s Service) LinkReviewed(ctx context.Context, opt LinkOptions, c Consent, out io.Writer) (LinkResult, Review, error) {
	rev, err := s.Review(opt.Dir)
	if err != nil {
		return LinkResult{Plan: rev.Plan}, rev, err
	}
	if len(rev.Changes) > 0 {
		WriteReview(out, rev)
		if err := rev.Decide(c); err != nil {
			return LinkResult{Plan: rev.Plan}, rev, err
		}
	}
	opt.ExpectHash, opt.Approve = rev.Hash, true
	res, err := s.Link(ctx, opt)
	return res, rev, err
}

// approve records as approved: what was approved and is still in the
// manifest, plus every entry Link acted on without an error. Nothing is
// written when that is what the record already holds.
func (s Service) approve(p Plan, acts []Action) error {
	cur := map[string]bool{}
	for _, l := range p.Manifest.Links {
		cur[canonical(l).key()] = true
	}
	keep := map[string]ApprovedLink{}
	for _, a := range p.approved {
		if cur[a.key()] {
			keep[a.key()] = a
		}
	}
	for _, a := range acts {
		if a.Err == nil {
			c := canonical(a.Item.Link)
			keep[c.key()] = c
		}
	}
	links := make([]ApprovedLink, 0, len(keep))
	for _, l := range keep {
		links = append(links, l)
	}
	if p.approvalRecorded && LinksHash(links) == LinksHash(p.approved) {
		return nil
	}
	return s.Store.SaveApproval(Approval{Repo: p.Repo, Links: links})
}

// WriteReview prints a review: one line per added (+), changed (~) or
// removed (-) entry with its destination as the manifest writes it, the
// expanded path when it differs, its source, and "[sensitive]" for a
// sensitive destination. File contents are never shown. Everything is
// escaped (Printable).
func WriteReview(w io.Writer, r Review) {
	if len(r.Changes) == 0 {
		return
	}
	where := Printable(filepath.Join(r.Repo, ManifestFile))
	if r.First {
		fmt.Fprintf(w, "envmgr: the links of %s were not approved yet:\n", where)
	} else {
		fmt.Fprintf(w, "envmgr: the links of %s changed since you approved them:\n", where)
	}
	for _, c := range r.Changes {
		mark := map[ChangeKind]string{ChangeAdded: "+", ChangeChanged: "~", ChangeRemoved: "-"}[c.Kind]
		line := "  " + mark + " " + Printable(c.Link.Dest)
		if c.Path != "" && c.Path != c.Link.Dest {
			line += " (" + Printable(c.Path) + ")"
		}
		line += " <- " + Printable(c.Link.Src)
		if c.Was != nil {
			line += " (was " + Printable(describeWas(*c.Was, c.Link)) + ")"
		}
		if c.Kind == ChangeRemoved {
			line += " (no longer in the manifest; envmgr does not unlink it)"
		}
		if c.Sensitive {
			line += "  [sensitive]"
		}
		fmt.Fprintln(w, line)
	}
}

// describeWas says what changed in an approved entry.
func describeWas(was, now ApprovedLink) string {
	var parts []string
	if was.Src != now.Src {
		parts = append(parts, "<- "+was.Src)
	}
	if strings.Join(was.OS, ",") != strings.Join(now.OS, ",") {
		parts = append(parts, "os ["+strings.Join(was.OS, ",")+"]")
	}
	if strings.Join(was.Requires, ",") != strings.Join(now.Requires, ",") {
		parts = append(parts, "requires ["+strings.Join(was.Requires, ",")+"]")
	}
	return strings.Join(parts, ", ")
}
