package profile

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// MaskedValue is shown instead of a variable value. It does not reveal length.
const MaskedValue = "********"

// Sections of a profile for Write.
const (
	SectionAll   = ""
	SectionVars  = "vars"
	SectionHosts = "hosts"
)

// CheckSection validates a --section value.
func CheckSection(s string) error {
	switch s {
	case SectionAll, "all", SectionVars, SectionHosts:
		return nil
	}
	return fmt.Errorf("invalid --section %q: use vars or hosts", s)
}

// Write prints a profile: variables as sorted NAME=value lines (values masked
// unless reveal), secret references sorted among them as "NAME -> gopass
// path" lines (never resolved, also with reveal), and hosts entries as
// "IP NAME... [# comment]" lines (hosts are not secret). section limits the
// output to one part ("vars" includes the references). In the full view a
// "# variables" / "# hosts" header precedes each part only when the profile
// has hosts entries, so a variables-only profile prints exactly as before.
func Write(w io.Writer, p Profile, reveal bool, section string) error {
	if section == "all" {
		section = SectionAll
	}
	headers := section == SectionAll && len(p.Hosts) > 0
	if section != SectionHosts {
		if err := writeVariables(w, p, reveal, headers); err != nil {
			return err
		}
	}
	if section != SectionVars {
		if err := writeHosts(w, p, headers); err != nil {
			return err
		}
	}
	return nil
}

type variableLine struct{ name, text string }

func variableLines(p Profile, reveal bool) []variableLine {
	lines := make([]variableLine, 0, len(p.Vars)+len(p.Secrets))
	for k, v := range p.Vars {
		shown := MaskedValue
		if reveal {
			shown = printable(v)
		}
		lines = append(lines, variableLine{name: k, text: k + "=" + shown})
	}
	for k, ref := range p.Secrets {
		lines = append(lines, variableLine{name: k, text: k + " -> " + ref.Describe()})
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].name != lines[j].name {
			return lines[i].name < lines[j].name
		}
		return lines[i].text < lines[j].text
	})
	return lines
}

// printable returns v unchanged unless it holds a non-printable character (a
// newline, a terminal escape, a bidirectional override); then it returns v
// quoted and escaped. A value chosen on another machine must not hide itself
// or forge lines while it is being reviewed with --reveal.
func printable(v string) string {
	if strings.IndexFunc(v, isUnprintable) < 0 {
		return v
	}
	return strconv.Quote(v)
}

func isUnprintable(r rune) bool { return !strconv.IsPrint(r) }

func writeVariables(w io.Writer, p Profile, reveal, headers bool) error {
	lines := variableLines(p, reveal)
	if headers && len(lines) > 0 {
		if _, err := fmt.Fprintln(w, "# variables"); err != nil {
			return err
		}
	}
	for _, l := range lines {
		if _, err := fmt.Fprintln(w, l.text); err != nil {
			return err
		}
	}
	return nil
}

func writeHosts(w io.Writer, p Profile, headers bool) error {
	if headers {
		if _, err := fmt.Fprintln(w, "# hosts"); err != nil {
			return err
		}
	}
	for _, e := range p.Hosts {
		line := e.IP + " " + strings.Join(e.Names, " ")
		if e.Comment != "" {
			line += "  # " + e.Comment
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}
