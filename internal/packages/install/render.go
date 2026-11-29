package install

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages"
)

// Every text these functions print came from envmgr itself or passed
// packages.Safe (Item fields are made safe when they are built; arguments
// are shown with displayArg), so nothing a file, a catalog, the machine or a
// program's error says can move the cursor or hide text.

var bareArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./\\#-]+$`)

// displayArg shows an argument for reading: bare when it holds only plain
// characters, else in double quotes, or Go-quoted when it is not safe text or
// holds a double quote.
func displayArg(a string) string {
	switch {
	case a != "" && bareArg.MatchString(a):
		return a
	case !strings.Contains(a, `"`) && packages.Safe(a) == a:
		return `"` + a + `"`
	}
	return strconv.Quote(a)
}

func displayLine(env, argv []string, marker string) string {
	parts := make([]string, 0, len(env)+len(argv))
	for _, e := range env {
		parts = append(parts, displayArg(e))
	}
	for _, a := range argv {
		parts = append(parts, displayArg(a))
	}
	line := strings.Join(parts, " ")
	if marker != "" {
		line += "  (" + marker + ")"
	}
	return line
}

// WritePreview writes what will run and what will not, for the confirmation
// (phase 5 plan, section 2): warnings and notes first, then the steps in the
// order they run (elevated first), each with its notes, then the entries
// that need a person, failed already, are present or skipped. The caller
// asks the question after it.
func (p *Prepared) WritePreview(w io.Writer) error {
	var b strings.Builder
	for _, wn := range p.allWarnings() {
		b.WriteString("warning: " + wn + "\n")
	}
	for _, n := range p.notes {
		b.WriteString(n + "\n")
	}
	if h := p.reviewHeader(); h != "" {
		b.WriteString(h + "\n")
	}
	groups := []struct {
		title string
		match func(Step) bool
	}{
		{"Will run with sudo", func(s Step) bool { return s.Sudo }},
		{"Will run as root", func(s Step) bool { return !s.Sudo && s.Marker == markerRoot }},
		{"Will run as administrator", func(s Step) bool { return !s.Sudo && s.Marker == markerAdmin }},
		{"Without elevation", func(s Step) bool { return !s.Sudo && s.Marker == "" }},
	}
	for _, g := range groups {
		var lines []string
		for _, st := range p.steps {
			if !g.match(st.pub) {
				continue
			}
			lines = append(lines, "  "+st.pub.Line())
			for _, n := range st.pub.Notes {
				lines = append(lines, "      ("+packages.Safe(n)+")")
			}
		}
		if len(lines) > 0 {
			fmt.Fprintf(&b, "%s (%d):\n%s\n", g.title, countSteps(p.steps, g.match), strings.Join(lines, "\n"))
		}
	}
	writeItemGroups(&b, p.decidedItems())
	if len(p.steps) == 0 {
		b.WriteString("Nothing to run.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func countSteps(steps []step, match func(Step) bool) int {
	n := 0
	for _, s := range steps {
		if match(s.pub) {
			n++
		}
	}
	return n
}

// writeItemGroups lists items that are not steps, grouped by outcome.
func writeItemGroups(b *strings.Builder, items []Item) {
	order := []struct {
		o     Outcome
		title string
	}{{NeedsPerson, "Needs you"}, {Failed, "Failed"}, {NotRun, "Not run"}, {Interrupted, "Interrupted"}, {Already, "Already present"}, {Skipped, "Skipped"}}
	for _, g := range order {
		var lines []string
		for _, it := range items {
			if it.Outcome != g.o {
				continue
			}
			line := "  " + it.Name
			if it.Manager != "" {
				line += " (" + string(it.Manager) + ")"
			}
			if it.Reason != "" {
				line += ": " + it.Reason
			}
			lines = append(lines, line)
			if it.Command != "" && (g.o == NeedsPerson || g.o == Failed) {
				lines = append(lines, "      "+it.Command)
			}
		}
		if len(lines) > 0 {
			fmt.Fprintf(b, "%s (%d):\n%s\n", g.title, countItems(items, g.o), strings.Join(lines, "\n"))
		}
	}
}

func countItems(items []Item, o Outcome) int {
	n := 0
	for _, it := range items {
		if it.Outcome == o {
			n++
		}
	}
	return n
}

// WriteSummary writes the end of a run: the counts, one line per entry that
// did not finish with the retry command, the warnings, and the restart
// notes.
func (r Report) WriteSummary(w io.Writer) error {
	var b strings.Builder
	counts := map[Outcome]int{}
	for _, it := range r.Items {
		counts[it.Outcome]++
	}
	var parts []string
	for _, o := range []Outcome{Installed, Already, Failed, NeedsPerson, NotRun, Interrupted, Skipped} {
		if counts[o] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", o, counts[o]))
		}
	}
	if len(parts) == 0 {
		parts = []string{"nothing to do"}
	}
	b.WriteString(strings.Join(parts, ", ") + "\n")
	for _, it := range r.Items {
		switch it.Outcome {
		case Installed, Already, Skipped:
			continue
		}
		line := fmt.Sprintf("  %-11s %s", it.Outcome, it.Name)
		if it.Reason != "" {
			line += "  " + it.Reason
		}
		if it.Retry != "" {
			line += ". Retry: " + it.Retry
		}
		b.WriteString(line + "\n")
	}
	for _, wn := range r.Warnings {
		b.WriteString("warning: " + wn + "\n")
	}
	if r.Reboot {
		b.WriteString("Restart the computer to finish an install.\n")
	}
	if len(r.NewShell) > 0 {
		b.WriteString("Open a new terminal before using newly installed tools (" + strings.Join(r.NewShell, ", ") + ").\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// PrintLines are the steps as shell command lines for --print: POSIX shell
// quoting, or PowerShell (call operator and single quotes) on Windows; a
// comment carries the marker. They have no error handling: running them is
// the person's own act, and the caller says so.
func (p *Prepared) PrintLines() []string {
	windows := p.plan.Machine.OS == "windows"
	var out []string
	for _, st := range p.steps {
		var line string
		if windows {
			line = powershellLine(st.pub.Env, st.pub.Argv)
		} else {
			line = posixLine(st.pub.Env, st.pub.Argv)
		}
		if st.pub.Marker != "" {
			line += "  # " + st.pub.Marker
		}
		out = append(out, line)
	}
	return out
}

var posixBare = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// posixQuote: bare when it holds only plain characters and does not start
// with '=' (zsh expands a leading '=word' to a program's path), else in
// single quotes. A ' or \ inside is written outside the quotes, escaped
// ('\” and '\\'), so the word reads the same in sh, bash, zsh and fish
// (fish treats \' and \\ as escapes even inside single quotes, so a
// trailing backslash there would otherwise swallow the closing quote).
func posixQuote(a string) string {
	if a != "" && posixBare.MatchString(a) && a[0] != '=' {
		return a
	}
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range a {
		switch r {
		case '\'':
			b.WriteString(`'\''`)
		case '\\':
			b.WriteString(`'\\'`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func posixLine(env, argv []string) string {
	var parts []string
	for _, e := range env {
		name, val, _ := strings.Cut(e, "=")
		parts = append(parts, posixName(name)+"="+posixQuote(val))
	}
	for _, a := range argv {
		parts = append(parts, posixQuote(a))
	}
	return strings.Join(parts, " ")
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// posixName is a variable name for an assignment prefix. The drivers only
// add fixed names; anything else is quoted, so it cannot become code (the
// shell then runs it as a word, which fails).
func posixName(n string) string {
	if envName.MatchString(n) {
		return n
	}
	return posixQuote(n)
}

var psBare = regexp.MustCompile(`^[A-Za-z0-9_+=:,./\\-]+$`)

// psSingle is s as a PowerShell single-quoted string. PowerShell ends a
// single-quoted string at ' and also at the typographic quotes U+2018,
// U+2019, U+201A and U+201B, and reads any of them doubled as that one
// character, so each of the five is doubled (as PowerShell's own
// CodeGeneration.EscapeSingleQuotedStringContent does). Nothing else is
// special inside single quotes.
func psSingle(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		b.WriteRune(r)
		if isPSSingleQuote(r) {
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func isPSSingleQuote(r rune) bool {
	switch r {
	case '\'', '‘', '’', '‚', '‛':
		return true
	}
	return false
}

// psQuote: bare when it holds only plain characters (flags included:
// PowerShell passes them to a native program as they are), else psSingle.
func psQuote(a string) string {
	if a != "" && psBare.MatchString(a) {
		return a
	}
	return psSingle(a)
}

func powershellLine(env, argv []string) string {
	var parts []string
	for _, e := range env {
		name, val, _ := strings.Cut(e, "=")
		target := "$env:" + name
		if !envName.MatchString(name) {
			// ${env:...} with } and ` escaped by a backtick.
			target = "${env:" + strings.NewReplacer("`", "``", "}", "`}").Replace(name) + "}"
		}
		parts = append(parts, target+"="+psSingle(val)+";")
	}
	if len(argv) > 0 {
		parts = append(parts, "&", psSingle(argv[0]))
		for _, a := range argv[1:] {
			parts = append(parts, psQuote(a))
		}
	}
	return strings.Join(parts, " ")
}
