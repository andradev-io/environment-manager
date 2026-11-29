package packages

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/spf13/cobra"
)

const adoptLong = `Make a copied setup your own: remove its origin line, the mark that it is
a copy of someone else's setup, after you have read the whole file.

envmgr shows every group and item (also those that do not apply to this
machine, with their filters), what each would do here (manager, id and the
exact command), prefer, and the origin being removed, then asks. The answer
is no unless you type y. On yes only the origin line is removed, atomically;
if the file changed while you were reading, nothing is written.

Adopting installs nothing and approves nothing. There is no --yes: a person
must read and answer, so stdin and stderr must be a terminal. Anything typed
while the file is shown is thrown away before the question.

Exit codes: 0 adopted, answered no, or nothing to adopt; 1 invalid file, or
the file changed; 2 bad flags, no terminal, or typed-ahead input that could
not be thrown away.`

func (c *commandDefinition) adoptCommand() {
	var file string
	cmd := leaf(c.cmd, "adopt", "Make a copied setup your own (shows the whole file, then asks)", adoptLong, cobra.NoArgs,
		func(cmd *cobra.Command, _ []string) error {
			if err := checkValueFlags(cmd, "file"); err != nil {
				return err
			}
			return c.runAdopt(cmd, file)
		})
	cmd.Flags().StringVar(&file, "file", "", "package file (default: the dotfiles repository's, else the envmgr home's)")
}

func (c *commandDefinition) runAdopt(cmd *cobra.Command, file string) error {
	if !c.deps.terminal() {
		return refusef("envmgr packages adopt needs a terminal on stdin and stderr: a person must read the file and answer; nothing was changed")
	}
	svc, err := c.deps.service()
	if err != nil {
		return failed(err)
	}
	ctx := ctxOf(cmd)
	a, err := svc.PrepareAdopt(ctx, file)
	switch {
	case errors.Is(err, pkgfile.ErrNothingToAdopt):
		_, werr := fmt.Fprintln(cmd.OutOrStdout(), printable(err.Error())+"; it is judged by where it is.")
		return failed(werr)
	case errors.Is(err, pkgfile.ErrNoFile):
		return noFile(err)
	case err != nil:
		return failed(err)
	}
	stderr := cmd.ErrOrStderr()
	warn(stderr, a.Warnings)
	review, err := renderReview(a)
	if err != nil {
		return failed(fmt.Errorf("the file cannot be shown completely, so it is not adopted: %w", err))
	}
	if _, err := io.WriteString(stderr, review); err != nil {
		return failed(err)
	}
	// Input typed while the review was printed must not answer the
	// question. If it cannot be thrown away, no answer is taken.
	if err := c.deps.discard(stderr); err != nil {
		return refusef("%s; the question was not asked and nothing was changed", printable(err.Error()))
	}
	yes, err := c.deps.confirm(ctx, stderr, "Adopt this file as your own?")
	switch {
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		yes = false
	case err != nil:
		return failed(err)
	}
	stdout := cmd.OutOrStdout()
	if !yes {
		_, err := fmt.Fprintln(stdout, "Not adopted; nothing was changed.")
		return failed(err)
	}
	if err := a.Commit(); err != nil {
		return exitcode.New(exitcode.Failed, errors.New(printable(err.Error())))
	}
	_, err = fmt.Fprintf(stdout, "Adopted %s: its origin line (line %d) was removed and nothing else changed. Nothing was installed or approved.\n",
		ipkg.Safe(a.Location.Path), a.OriginLine)
	return failed(err)
}

// renderReview is the whole review of an adoption: the origin being
// removed, what changes, the machine, then every group and item of the file
// as it will be in effect, with what each would do here. Every text from
// the file, the catalog or the machine is shown through ipkg.Safe (quoted
// when it is not plain text). Anything the review cannot show (an action
// of an unknown kind, an entry missing for an item) is an error: then the
// file is not adopted.
func renderReview(a *ipkg.Adoption) (string, error) {
	f := a.File
	if f == nil || len(a.Plans) != len(f.Groups) {
		return "", errors.New("the plan does not cover every group")
	}
	var b strings.Builder
	b.WriteString("\nPackage file: " + ipkg.Safe(a.Location.Path) + "\n")
	b.WriteString("It is marked as a copy of someone else's setup:\n")
	b.WriteString("  ref       " + strconv.Quote(a.OriginRef) + "\n")
	if a.OwnerID > 0 {
		fmt.Fprintf(&b, "  owner id  %d\n", a.OwnerID)
	} else {
		b.WriteString("  owner id  (none)\n")
	}
	fmt.Fprintf(&b, "Adopting removes line %d and nothing else:\n    %s\n", a.OriginLine, ipkg.Safe(a.OriginText))
	b.WriteString("Afterwards envmgr treats the file as your own: its own ids (mappings) and\n" +
		"program names are used, and plans no longer say it is someone else's setup.\n" +
		"Adopting installs nothing and approves nothing.\n")
	if a.Header.RepoFile {
		b.WriteString("The file belongs to your dotfiles repository: installing from it still asks first.\n")
	}
	for _, n := range a.Notes {
		b.WriteString("Note: " + printable(n) + "\n")
	}

	header, err := planHeader(a.Header)
	if err != nil {
		return "", err
	}
	b.WriteString("\nThis machine:\n" + indent(header, "  "))

	b.WriteString("\nThe file as it will be in effect")
	if a.Comments > 0 {
		fmt.Fprintf(&b, " (%d comment %s kept but not shown; comments have no effect)", a.Comments, plural(a.Comments, "line", "lines"))
	}
	b.WriteString(":\n")
	fmt.Fprintf(&b, "  version: %d\n", f.Version)
	if f.Description != "" {
		b.WriteString("  description: " + ipkg.Safe(f.Description) + "\n")
	}
	if len(f.Prefer) > 0 {
		b.WriteString("  prefer:\n")
		oses := make([]string, 0, len(f.Prefer))
		for os := range f.Prefer {
			oses = append(oses, os)
		}
		sort.Strings(oses)
		for _, os := range oses {
			b.WriteString("    " + ipkg.Safe(os) + ": " + safeList(f.Prefer[os]))
			if contains(f.Prefer[os], "release") {
				b.WriteString("   (release has no effect)")
			}
			b.WriteString("\n")
		}
	} else {
		b.WriteString("  prefer: (none: each system's default order)\n")
	}
	fmt.Fprintf(&b, "  groups: %d\n", len(f.Groups))
	for gi, g := range f.Groups {
		p := a.Plans[gi]
		byName := make(map[string]plan.Entry, len(p.Entries))
		for _, e := range p.Entries {
			byName[e.Name] = e
		}
		fmt.Fprintf(&b, "    %s (%d %s)\n", ipkg.Safe(g.Name), len(g.Items), plural(len(g.Items), "item", "items"))
		for _, it := range g.Items {
			e, ok := byName[it.Name]
			if !ok {
				return "", fmt.Errorf("group %s: item %s was not planned", ipkg.Safe(g.Name), ipkg.Safe(it.Name))
			}
			line := "      " + ipkg.Safe(it.Name)
			if it.Line > 0 {
				// File is the adopted text: give the line in the file as it is now.
				n := it.Line
				if a.OriginLine > 0 && n >= a.OriginLine {
					n++
				}
				line += fmt.Sprintf("  (line %d)", n)
			}
			b.WriteString(line + "\n")
			for _, o := range itemOptions(it) {
				b.WriteString("          " + o + "\n")
			}
			here, err := entryText(p, e)
			if err != nil {
				return "", err
			}
			for i, h := range here {
				lead := "          here: "
				if i > 0 {
					lead = "                "
				}
				b.WriteString(lead + h + "\n")
			}
		}
	}
	// Repeated right before the question, so it has not scrolled away.
	owner := "no owner id"
	if a.OwnerID > 0 {
		owner = fmt.Sprintf("owner id %d", a.OwnerID)
	}
	fmt.Fprintf(&b, "\nAdopting %s removes its origin line %d (ref %s, %s) and makes it your own.\n",
		ipkg.Safe(a.Location.Path), a.OriginLine, strconv.Quote(a.OriginRef), owner)
	return b.String(), nil
}

// planHeader is the Machine and Managers lines of p (RenderText's header
// without the file lines, which the review shows itself).
func planHeader(p plan.Plan) (string, error) {
	var buf bytes.Buffer
	if err := plan.RenderText(&buf, p); err != nil {
		return "", err
	}
	head, _, _ := strings.Cut(buf.String(), "\n\n")
	var keep []string
	for _, l := range strings.Split(head, "\n") {
		if strings.HasPrefix(l, "Machine: ") || strings.HasPrefix(l, "Managers: ") {
			keep = append(keep, l)
		}
	}
	if len(keep) != 2 {
		return "", errors.New("the machine description is incomplete")
	}
	return strings.Join(keep, "\n") + "\n", nil
}

// itemOptions lists every option of an item: filters, via, mappings and
// binaries. Nothing of an Item is left out (a test walks its fields).
func itemOptions(it pkgfile.Item) []string {
	var out []string
	if it.OS != nil {
		out = append(out, "os: "+safeList(it.OS))
	}
	if it.Arch != nil {
		out = append(out, "arch: "+safeList(it.Arch))
	}
	if it.Distro != nil {
		out = append(out, "distro: "+safeList(it.Distro))
	}
	if it.Via != "" {
		out = append(out, "via: "+ipkg.Safe(string(it.Via)))
	}
	ms := make([]string, 0, len(it.Map))
	for m := range it.Map {
		ms = append(ms, string(m))
	}
	sort.Strings(ms)
	for _, m := range ms {
		mp := it.Map[pkgid.Manager(m)]
		s := "your id for " + ipkg.Safe(m) + ": " + ipkg.Safe(mp.ID)
		if mp.Bucket != "" {
			s += " (bucket " + ipkg.Safe(mp.Bucket) + ")"
		}
		out = append(out, s)
	}
	if it.Binaries != nil {
		if len(it.Binaries) == 0 {
			out = append(out, "binaries: (none: no presence check)")
		} else {
			out = append(out, "binaries: "+safeList(it.Binaries))
		}
	}
	return out
}

// entryText is what an entry would do on this machine.
func entryText(p plan.Plan, e plan.Entry) ([]string, error) {
	switch e.Status {
	case plan.Install:
		if e.Action == nil {
			return nil, fmt.Errorf("package %s: install without an action", ipkg.Safe(e.Name))
		}
		if _, err := e.Action.Canonical(); err != nil {
			return nil, fmt.Errorf("package %s: %w", ipkg.Safe(e.Name), err)
		}
		if e.Action.Kind != plan.ActionCommand || e.Action.Command == nil {
			return nil, fmt.Errorf("package %s: an action envmgr cannot show", ipkg.Safe(e.Name))
		}
		c := e.Action.Command
		from := "the catalog"
		if e.Source == plan.SourceFile {
			from = "your file"
		}
		id := ipkg.Safe(e.ID)
		if e.Bucket != "" {
			id = ipkg.Safe(e.Bucket) + "/" + id
		}
		out := []string{fmt.Sprintf("install with %s, id %s (from %s)", ipkg.Safe(string(e.Manager)), id, from)}
		out = append(out, "command: "+commandText(p, c.Path, c.Args, c.Elevate))
		if len(c.Env) > 0 {
			out = append(out, "environment: "+safeList(c.Env))
		}
		for _, n := range c.Notes {
			out = append(out, "("+ipkg.Safe(n)+")")
		}
		return out, nil
	case plan.Present:
		return []string{"present: " + ipkg.Safe(e.FoundAt) + " was found (no package manager was asked)"}, nil
	case plan.Manual, plan.Blocked, plan.Skipped, plan.Unknown:
		t := ipkg.Safe(string(e.Status))
		if e.Reason != "" {
			t += ": " + ipkg.Safe(e.Reason)
		}
		out := []string{t}
		if e.HowTo != "" {
			out = append(out, "see "+ipkg.Safe(e.HowTo))
		}
		for _, m := range e.Manual {
			s := "not run by envmgr: " + ipkg.Safe(m.Note)
			if m.URL != "" {
				s += " " + ipkg.Safe(m.URL)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("package %s: status %s cannot be shown", ipkg.Safe(e.Name), ipkg.Safe(string(e.Status)))
}

var bareArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./\\#-]+$`)

// commandText shows a command for reading (not for pasting into a shell).
func commandText(p plan.Plan, path string, args []string, elevate bool) string {
	parts := make([]string, 0, len(args)+2)
	if elevate && p.Machine.OS != "windows" && !p.Machine.Privilege.Root {
		parts = append(parts, "sudo")
	}
	for _, a := range append([]string{path}, args...) {
		switch {
		case bareArg.MatchString(a):
			parts = append(parts, a)
		case !strings.Contains(a, `"`) && ipkg.Safe(a) == a:
			parts = append(parts, `"`+a+`"`)
		default:
			parts = append(parts, strconv.Quote(a))
		}
	}
	s := strings.Join(parts, " ")
	if elevate && p.Machine.OS == "windows" && !p.Machine.Privilege.Elevated {
		s += "   (needs an elevated terminal)"
	}
	return s
}

func safeList(list []string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = ipkg.Safe(s)
	}
	return strings.Join(out, ", ")
}

func indent(s, pre string) string {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = pre + l
	}
	return strings.Join(lines, "\n") + "\n"
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
