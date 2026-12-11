package plan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// PlanVersion is the version of the JSON document (section 7).
const PlanVersion = 1

// safe returns s when it is safe for a terminal (pkgid.CheckText: one line,
// no control, format, bidi, separator or private-use characters), else s
// quoted with Go escapes.
func safe(s string) string {
	if pkgid.CheckText(s, utf8.RuneCountInString(s)) == nil {
		return s
	}
	return strconv.Quote(s)
}

// checkActions refuses a plan holding an action that cannot be encoded (an
// unknown kind): renderers show nothing of it.
func checkActions(p Plan) error {
	for _, e := range p.Entries {
		if e.Action == nil {
			continue
		}
		if _, err := e.Action.Canonical(); err != nil {
			return fmt.Errorf("package %s: %w", safe(e.Name), err)
		}
	}
	return nil
}

// RenderText writes the plan for a person (section 2): a header, one line
// per entry, and a footer that says nothing was run.
func RenderText(w io.Writer, p Plan) error {
	if err := checkActions(p); err != nil {
		return err
	}
	var b strings.Builder
	if p.FilePath != "" {
		b.WriteString("Package file: " + safe(p.FilePath))
		if p.RepoFile {
			b.WriteString(" (dotfiles repository)")
		}
		b.WriteString("\n")
	}
	if p.ThirdParty {
		ref := "someone else's file"
		if p.FileOrigin.Ref != "" {
			ref = safe(p.FileOrigin.Ref)
		}
		b.WriteString("Setup: " + ref + " (not reviewed by envmgr)\n")
	}
	if p.LocalCatalog {
		fmt.Fprintf(&b, "Catalog: %s revision %d, from --catalog (not reviewed by envmgr)\n", safe(p.Catalog.ID), p.Catalog.Revision)
	}
	b.WriteString("Machine: " + describeMachine(p.Machine, p.Simulated) + "\n")
	b.WriteString(describeManagers(p.Managers) + "\n\n")

	nameW, statusW, mgrW := 0, 0, 0
	for _, e := range p.Entries {
		nameW = max(nameW, utf8.RuneCountInString(safe(e.Name)))
		statusW = max(statusW, utf8.RuneCountInString(safe(string(e.Status))))
		if e.Status == Install {
			mgrW = max(mgrW, utf8.RuneCountInString(managerLabel(e)))
		}
	}
	for _, e := range p.Entries {
		lead := fmt.Sprintf("  %s  %s  ", pad(safe(e.Name), nameW), pad(safe(string(e.Status)), statusW))
		if e.Status == Install && e.Action != nil && e.Action.Command != nil {
			label := pad(managerLabel(e), mgrW) + "  "
			b.WriteString(strings.TrimRight(lead+label+commandLine(p, e), " ") + "\n")
			indent := strings.Repeat(" ", utf8.RuneCountInString(lead+label))
			for _, n := range e.Action.Command.Notes {
				b.WriteString(indent + "(" + safe(n) + ")\n")
			}
			continue
		}
		b.WriteString(strings.TrimRight(lead+detail(e), " ") + "\n")
	}
	if len(p.Entries) > 0 {
		b.WriteString("\n")
	}
	b.WriteString(footer(p) + "\n")
	_, err := io.WriteString(w, b.String())
	return err
}

func pad(s string, w int) string {
	if n := utf8.RuneCountInString(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

func managerLabel(e Entry) string {
	l := safe(string(e.Manager))
	if e.Source == SourceFile {
		l += " (from your file)"
	}
	return l
}

func describeMachine(m platform.Machine, simulated bool) string {
	var parts []string
	head := safe(m.OS) + "/" + safe(m.Arch)
	if simulated {
		head = "SIMULATED " + head
	}
	parts = append(parts, head)
	if m.OS == "linux" {
		d := safe(m.Distro.ID)
		if m.Distro.VersionID != "" {
			d += " " + safe(m.Distro.VersionID)
		}
		if len(m.Distro.IDLike) > 0 {
			like := make([]string, len(m.Distro.IDLike))
			for i, l := range m.Distro.IDLike {
				like[i] = safe(l)
			}
			d += " (like " + strings.Join(like, ", ") + ")"
		}
		parts = append(parts, d)
	}
	if m.WSL {
		parts = append(parts, "WSL")
	}
	if m.Privilege.Root {
		parts = append(parts, "root")
	}
	if m.Privilege.Elevated {
		parts = append(parts, "administrator")
	}
	return strings.Join(parts, ", ")
}

func describeManagers(list []platform.ManagerInfo) string {
	var ok, missing []string
	for _, i := range list {
		name := safe(string(i.Manager))
		switch {
		case usable(i):
			switch {
			case i.Pending:
				name += " (installed first)"
			case i.Manager == pkgid.Flatpak && i.FlatpakScope != "":
				name += " (" + safe(i.FlatpakScope) + ", flathub)"
			case i.Manager == pkgid.Scoop && len(i.Buckets) > 0:
				bs := make([]string, len(i.Buckets))
				for j, bk := range i.Buckets {
					bs[j] = safe(bk)
				}
				name += " (buckets " + strings.Join(bs, ", ") + ")"
			}
			ok = append(ok, name)
		case i.HowTo != "":
			missing = append(missing, name+" ("+safe(i.Why)+")")
		}
	}
	line := "Managers: none"
	if len(ok) > 0 {
		line = "Managers: " + strings.Join(ok, ", ")
	}
	if len(missing) > 0 {
		line += "      Not usable: " + strings.Join(missing, ", ")
	}
	return line
}

var bareArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./\\#-]+$`)

// displayArg shows an argument for reading (not for pasting into a shell):
// bare when it holds only plain characters, else in double quotes, or Go
// quoted when it is not safe text or holds a double quote.
func displayArg(a string) string {
	switch {
	case bareArg.MatchString(a):
		return a
	case !strings.Contains(a, `"`) && safe(a) == a:
		return `"` + a + `"`
	}
	return strconv.Quote(a)
}

// needsSudo: an elevated command on Unix when envmgr is not root.
func needsSudo(p Plan, e Entry) bool {
	c := e.Action.Command
	return c.Elevate && p.Machine.OS != "windows" && !p.Machine.Privilege.Root
}

// needsAdmin: an elevated command on Windows outside an elevated terminal.
func needsAdmin(p Plan, e Entry) bool {
	c := e.Action.Command
	return c.Elevate && p.Machine.OS == "windows" && !p.Machine.Privilege.Elevated
}

func commandLine(p Plan, e Entry) string {
	c := e.Action.Command
	parts := make([]string, 0, len(c.Args)+2)
	if needsSudo(p, e) {
		parts = append(parts, "sudo")
	}
	parts = append(parts, displayArg(c.Path))
	for _, a := range c.Args {
		parts = append(parts, displayArg(a))
	}
	return strings.Join(parts, " ")
}

func manualText(list []catalog.Manual) string {
	var parts []string
	for _, m := range list {
		t := safe(m.Note)
		if m.URL != "" {
			t += " " + safe(m.URL)
		}
		parts = append(parts, t)
	}
	return "not run by envmgr: " + strings.Join(parts, "; ")
}

func detail(e Entry) string {
	switch e.Status {
	case Manual:
		if len(e.Manual) > 0 {
			// The reason is shown too when it says more than "not run".
			if e.Reason != "" && e.Reason != ReasonNotRun {
				return strings.TrimSuffix(safe(e.Reason), "; "+ReasonNotRun) + "; " + manualText(e.Manual)
			}
			return manualText(e.Manual)
		}
		return safe(e.Reason)
	case Blocked:
		t := safe(e.Reason)
		if e.HowTo != "" {
			t += " " + safe(e.HowTo)
		}
		if len(e.Manual) > 0 {
			t += "; " + manualText(e.Manual)
		}
		return t
	}
	return safe(e.Reason)
}

func footer(p Plan) string {
	counts := map[Status]int{}
	sudo, admin := 0, 0
	for _, e := range p.Entries {
		counts[e.Status]++
		if e.Status == Install && e.Action != nil && e.Action.Command != nil {
			if needsSudo(p, e) {
				sudo++
			}
			if needsAdmin(p, e) {
				admin++
			}
		}
	}
	run := fmt.Sprintf("%d to run", counts[Install])
	switch {
	case sudo == 1:
		run += " (1 needs sudo)"
	case sudo > 1:
		run += fmt.Sprintf(" (%d need sudo)", sudo)
	}
	switch {
	case admin == 1:
		run += " (1 needs an elevated terminal)"
	case admin > 1:
		run += fmt.Sprintf(" (%d need an elevated terminal)", admin)
	}
	parts := []string{run}
	for _, s := range []Status{Present, Manual, Blocked, Skipped, Unknown} {
		if n := counts[s]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s))
		}
	}
	out := strings.Join(parts, ", ") + ". Nothing was run."
	if counts[Present] > 0 {
		out += "\nPresent means a binary was found; envmgr did not ask the package managers."
	}
	return out
}

// JSON document (section 7: {"planVersion": 1, "id": ..., "machine": ...,
// "thirdParty": ..., "entries": [...]}; an action is {"kind": "command",
// "command": {...}}).

type jsonPlan struct {
	PlanVersion  int           `json:"planVersion"`
	ID           string        `json:"id"`
	Simulated    bool          `json:"simulated"`
	Machine      jsonMachine   `json:"machine"`
	Managers     []jsonManager `json:"managers"`
	ThirdParty   bool          `json:"thirdParty"`
	LocalCatalog bool          `json:"localCatalog"`
	NeedsReview  bool          `json:"needsReview"`
	RepoFile     bool          `json:"repoFile"`
	File         *jsonFile     `json:"file,omitempty"`
	Catalog      jsonCatalog   `json:"catalog"`
	Entries      []jsonEntry   `json:"entries"`
}

type jsonMachine struct {
	OS       string      `json:"os"`
	Arch     string      `json:"arch"`
	Distro   *jsonDistro `json:"distro,omitempty"`
	WSL      bool        `json:"wsl"`
	Root     bool        `json:"root"`
	Elevated bool        `json:"elevated"`
}

type jsonDistro struct {
	ID        string   `json:"id"`
	IDLike    []string `json:"idLike"`
	VersionID string   `json:"versionId"`
}

type jsonManager struct {
	Manager      string   `json:"manager"`
	Usable       bool     `json:"usable"`
	Path         string   `json:"path,omitempty"`
	Why          string   `json:"why,omitempty"`
	HowTo        string   `json:"howTo,omitempty"`
	Buckets      []string `json:"buckets,omitempty"`
	FlatpakScope string   `json:"flatpakScope,omitempty"`
}

type jsonFile struct {
	Path   string     `json:"path"`
	Hash   string     `json:"hash"`
	Origin jsonOrigin `json:"origin"`
}

type jsonOrigin struct {
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	OwnerID int64  `json:"ownerId"`
}

type jsonCatalog struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

type jsonEntry struct {
	Name    string       `json:"name"`
	Status  string       `json:"status"`
	Manager string       `json:"manager,omitempty"`
	ID      string       `json:"id,omitempty"`
	Bucket  string       `json:"bucket,omitempty"`
	Source  string       `json:"source,omitempty"`
	Action  *jsonAction  `json:"action,omitempty"`
	Reason  string       `json:"reason,omitempty"`
	HowTo   string       `json:"howTo,omitempty"`
	Manual  []jsonManual `json:"manual,omitempty"`
	FoundAt string       `json:"foundAt,omitempty"`
}

type jsonAction struct {
	Kind    string       `json:"kind"`
	Command *jsonCommand `json:"command"`
}

type jsonCommand struct {
	Path    string   `json:"path"`
	Args    []string `json:"args"`
	Env     []string `json:"env"`
	Elevate bool     `json:"elevate"`
	Notes   []string `json:"notes"`
}

type jsonManual struct {
	When jsonWhen `json:"when"`
	Note string   `json:"note"`
	URL  string   `json:"url,omitempty"`
}

type jsonWhen struct {
	OS         []string          `json:"os,omitempty"`
	Arch       []string          `json:"arch,omitempty"`
	Distro     []string          `json:"distro,omitempty"`
	MinVersion map[string]string `json:"minVersion,omitempty"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// RenderJSON writes the plan as JSON (section 7), indented, with every
// character that is unsafe for a terminal escaped as \uXXXX (encoding/json
// leaves C1 controls, DEL and bidi characters raw).
func RenderJSON(w io.Writer, p Plan) error {
	if err := checkActions(p); err != nil {
		return err
	}
	doc := jsonPlan{
		PlanVersion:  PlanVersion,
		ID:           p.ID(),
		Simulated:    p.Simulated,
		Machine:      jsonMachine{OS: p.Machine.OS, Arch: p.Machine.Arch, WSL: p.Machine.WSL, Root: p.Machine.Privilege.Root, Elevated: p.Machine.Privilege.Elevated},
		Managers:     []jsonManager{},
		ThirdParty:   p.ThirdParty,
		LocalCatalog: p.LocalCatalog,
		NeedsReview:  p.NeedsReview(),
		RepoFile:     p.RepoFile,
		Catalog:      jsonCatalog{ID: p.Catalog.ID, Revision: p.Catalog.Revision},
		Entries:      []jsonEntry{},
	}
	if p.Machine.OS == "linux" {
		d := p.Machine.Distro
		doc.Machine.Distro = &jsonDistro{ID: d.ID, IDLike: nonNil(d.IDLike), VersionID: d.VersionID}
	}
	for _, i := range p.Managers {
		doc.Managers = append(doc.Managers, jsonManager{Manager: string(i.Manager), Usable: usable(i), Path: i.Path, Why: i.Why, HowTo: i.HowTo, Buckets: i.Buckets, FlatpakScope: i.FlatpakScope})
	}
	if p.FilePath != "" || p.FileHash != "" || p.FileOrigin != (pkgfile.Origin{}) {
		doc.File = &jsonFile{Path: p.FilePath, Hash: p.FileHash, Origin: jsonOrigin{Kind: string(p.FileOrigin.Kind), Ref: p.FileOrigin.Ref, OwnerID: p.FileOrigin.OwnerID}}
	}
	for _, e := range p.Entries {
		je := jsonEntry{Name: e.Name, Status: string(e.Status), Manager: string(e.Manager), ID: e.ID, Bucket: e.Bucket,
			Source: e.Source, Reason: e.Reason, HowTo: e.HowTo, FoundAt: e.FoundAt}
		if a := e.Action; a != nil {
			c := a.Command
			je.Action = &jsonAction{Kind: string(a.Kind), Command: &jsonCommand{Path: c.Path, Args: nonNil(c.Args), Env: nonNil(c.Env), Elevate: c.Elevate, Notes: nonNil(c.Notes)}}
		}
		for _, m := range e.Manual {
			je.Manual = append(je.Manual, jsonManual{Note: m.Note, URL: m.URL,
				When: jsonWhen{OS: m.When.OS, Arch: m.When.Arch, Distro: m.When.Distro, MinVersion: m.When.MinVersion}})
		}
		doc.Entries = append(doc.Entries, je)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := w.Write(escapeUnsafe(buf.Bytes()))
	return err
}

// escapeUnsafe rewrites every rune that is unsafe for a terminal as a JSON
// \u escape. It is only applied to encoding/json output, where such runes can
// only appear inside strings (everything structural is ASCII), so the
// document keeps its meaning.
func escapeUnsafe(data []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(data))
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r < 0x7f || !unsafeRune(r) {
			out.Write(data[:size])
			data = data[size:]
			continue
		}
		if r > 0xFFFF {
			a, b := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, a, b)
		} else {
			fmt.Fprintf(&out, `\u%04x`, r)
		}
		data = data[size:]
	}
	return out.Bytes()
}

func unsafeRune(r rune) bool {
	switch {
	case r == utf8.RuneError:
		return true
	case unicode.Is(unicode.Cc, r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r),
		unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
		return true
	case r >= 0xFDD0 && r <= 0xFDEF, r&0xFFFE == 0xFFFE:
		return true
	}
	return false
}
