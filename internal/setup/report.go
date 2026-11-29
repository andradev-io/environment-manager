package setup

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// printable escapes control and format characters in text from steps, files
// and tools before the runner prints it.
func printable(s string) string { return prompt.Printable(s) }

// Entry is one step in the report.
type Entry struct {
	ID    ID
	Title string
	// Status is the last Detect result; DetectErr its error.
	Status    Status
	DetectErr error
	Outcome   Outcome
	// Reason is a short note: why it was skipped, what needs a person, the
	// error of a failure.
	Reason    string
	Leftovers []Leftover
	Changed   []string
	// Ran is true when Operation.Run was called.
	Ran bool
	// Planned is the preview of the operation (--plan, or before Run).
	Planned []Action
}

// Report is what a run did, in step order.
type Report struct {
	Entries     []Entry
	Interrupted bool // a signal arrived, or an operation was interrupted
	Quit        bool // the person quit, or input ended at a question
	Plan        bool
	Restarts    []Restart // added by this run
	Code        int       // the exit code (section 2)
}

// exitCode applies the precedence of section 2: 130, then 1, then 3, then 0.
func (r *Report) exitCode() int {
	failed, person := false, false
	for _, e := range r.Entries {
		switch e.Outcome {
		case Interrupted:
			r.Interrupted = true
		case Failed:
			failed = true
		case NeedsPerson:
			person = true
		case Done, AlreadyDone, Skipped, NotNeeded:
		default:
			failed = true // an outcome nobody knows is never success
		}
	}
	switch {
	case r.Interrupted:
		return 130
	case failed:
		return 1
	case person && !r.Plan:
		return 3
	default:
		return 0
	}
}

// knownOutcome reports whether o is one of the declared outcomes.
func knownOutcome(o Outcome) bool { return o >= Done && o <= NotNeeded }

// failedEntry: failed, or an outcome nobody knows (counted as failed).
func failedEntry(e Entry) bool { return e.Outcome == Failed || !knownOutcome(e.Outcome) }

// syncWriter serialises the runner's own writes with the signal goroutine.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// RedactURL hides credentials in s with the one redaction envmgr has,
// dotfiles.RedactSource, applied to each space-separated word: URL userinfo
// ("https://user:token@host" becomes "https://***@host"), query values and
// fragments ("?token=abc" becomes "?token=***"), and the password of an
// scp-style source ("user:pw@host:path" becomes "***@host:path"). A word
// "--flag=<value>" keeps its flag name and has its value redacted. An
// scp-style source without a password (git@host:path) and plain paths are
// left unchanged.
func RedactURL(s string) string {
	words := strings.Split(s, " ")
	for i, w := range words {
		words[i] = redactArg(w)
	}
	return strings.Join(words, " ")
}

// redactArg redacts one argument; "--flag=value" (or "-f=value") only in
// its value.
func redactArg(a string) string {
	if strings.HasPrefix(a, "-") {
		if name, value, ok := strings.Cut(a, "="); ok {
			return name + "=" + dotfiles.RedactSource(value)
		}
	}
	return dotfiles.RedactSource(a)
}

var (
	posixBare = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
	psBare    = regexp.MustCompile(`^[A-Za-z0-9_%+=:,./\\-]+$`)
)

// FormatCommand renders argv for the user's shell (PowerShell quoting on
// Windows, POSIX elsewhere), quoting only words that need it, with URL
// credentials redacted and control characters escaped. It is display text:
// steps put placeholders such as <value> in argv themselves.
func FormatCommand(goos string, argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		a = redactArg(a)
		switch {
		case goos == "windows" && psBare.MatchString(a), goos != "windows" && posixBare.MatchString(a):
			words[i] = a
		case goos == "windows":
			// One argument even when it needs [char] parts (typographic
			// quotes, which PowerShell also reads as quotes, and non-ASCII).
			words[i] = shell.PowerShellArg(a)
		default:
			words[i] = shell.BashQuote(a)
		}
	}
	return printable(strings.Join(words, " "))
}

func elevatedMark(a Action, env *Env) bool { return a.Elevated || env.ProcessElevated() }

func adminWord(env *Env) string {
	if env.Machine.OS == "windows" {
		return "runs as administrator"
	}
	return "runs as root"
}

// writePreview prints the actions of an operation, each with the equivalent
// command and what really runs.
func writePreview(w io.Writer, env *Env, acts []Action) {
	for _, a := range acts {
		var marks []string
		if elevatedMark(a, env) {
			marks = append(marks, adminWord(env))
		}
		if a.Network {
			marks = append(marks, "uses the network")
		}
		line := "  - " + printable(a.Summary)
		if len(marks) > 0 {
			line += "  [" + strings.Join(marks, ", ") + "]"
		}
		fmt.Fprintln(w, line)
		if a.Command != nil {
			fmt.Fprintf(w, "      Will run: %s\n", FormatCommand(env.Machine.OS, a.Command))
		}
		if a.Runs != nil {
			fmt.Fprintf(w, "      Runs:     %s\n", FormatCommand(env.Machine.OS, a.Runs))
		}
		for _, b := range a.Backups {
			fmt.Fprintf(w, "      Moves aside: %s\n", printable(b))
		}
	}
}

func writeFindings(w io.Writer, st Status) {
	for _, f := range st.Findings {
		item := printable(f.Item)
		fmt.Fprintf(w, "  %-10s %-10s %s\n", item, f.State.String(), printable(f.Detail))
		if f.Fix != "" {
			fmt.Fprintf(w, "  %-10s %-10s fix: %s\n", "", "", printable(f.Fix))
		}
	}
}

// writeCheck prints the check step's findings as the machine overview.
func writeCheck(w io.Writer, e Entry) {
	fmt.Fprintln(w, "Checking this machine (nothing is changed)")
	if e.DetectErr != nil {
		fmt.Fprintf(w, "  check failed: %s\n", printable(e.DetectErr.Error()))
		return
	}
	if e.Status.Summary != "" {
		fmt.Fprintf(w, "  %s\n", printable(e.Status.Summary))
	}
	for _, f := range e.Status.Findings {
		fmt.Fprintf(w, "  %-10s %s\n", printable(f.Item), printable(f.Detail))
		if f.Fix != "" {
			fmt.Fprintf(w, "  %-10s ! %s\n", "", printable(f.Fix))
		}
	}
	fmt.Fprintln(w)
}

// writeTable prints the overview table of the selected steps.
func writeTable(w io.Writer, entries []Entry) {
	if len(entries) == 0 {
		return
	}
	fmt.Fprintf(w, "  %-10s %-11s %s\n", "Step", "State", "")
	for _, e := range entries {
		state := e.Status.State.String()
		detail := e.Status.Summary
		if e.DetectErr != nil {
			state, detail = "failed", e.DetectErr.Error()
		}
		fmt.Fprintf(w, "  %-10s %-11s %s\n", printable(string(e.ID)), state, printable(detail))
	}
	fmt.Fprintln(w)
}

func names(entries []Entry, pick func(Entry) bool) []string {
	var out []string
	for _, e := range entries {
		if pick(e) {
			out = append(out, printable(string(e.ID)))
		}
	}
	return out
}

// writeSummary prints the end of a run (or of a plan).
func writeSummary(w io.Writer, env *Env, r *Report, command string) {
	if r.Plan {
		fmt.Fprintln(w, "Plan (nothing was changed)")
	} else {
		fmt.Fprintln(w, "Summary")
	}
	line := func(label string, ids []string, always bool) {
		if len(ids) == 0 && !always {
			return
		}
		v := strings.Join(ids, ", ")
		if v == "" {
			v = "none"
		}
		fmt.Fprintf(w, "  %-15s %s\n", label, v)
	}
	is := func(o Outcome) func(Entry) bool { return func(e Entry) bool { return e.Outcome == o } }
	planned := func(e Entry) bool { return r.Plan && e.Planned != nil && e.Outcome == Skipped }
	if r.Plan {
		line("to do", names(r.Entries, planned), false)
	} else {
		line("done", names(r.Entries, is(Done)), false)
	}
	line("already done", names(r.Entries, func(e Entry) bool { return e.Outcome == AlreadyDone && e.ID != IDCheck }), false)
	line("skipped", names(r.Entries, func(e Entry) bool { return e.Outcome == Skipped && !planned(e) }), false)
	line("not needed", names(r.Entries, is(NotNeeded)), false)
	line("needs a person", names(r.Entries, is(NeedsPerson)), false)
	line("interrupted", names(r.Entries, is(Interrupted)), false)
	line("failed", names(r.Entries, failedEntry), true)
	for _, e := range r.Entries {
		if failedEntry(e) {
			reason := e.Reason
			if reason == "" {
				reason = "failed"
			}
			id := printable(string(e.ID))
			fmt.Fprintf(w, "  %-15s %s: %s\n", "", id, printable(reason))
			if !r.Plan {
				fmt.Fprintf(w, "  %-15s retry: %s --step %s\n", "", printable(command), id)
			}
		}
	}
	first := true
	for _, e := range r.Entries {
		if e.Outcome == NeedsPerson && e.Reason != "" {
			label := ""
			if first {
				label, first = "by hand", false
			}
			fmt.Fprintf(w, "  %-15s %s: %s\n", label, printable(string(e.ID)), printable(e.Reason))
		}
		lefts := e.Leftovers
		if e.ID == IDCheck && e.Outcome == AlreadyDone {
			// Advice from the machine check (a blocking policy, say): listed
			// for the person, without changing the exit code.
			lefts = append(append([]Leftover(nil), lefts...), fromFindings(e.Status)...)
		}
		for _, l := range lefts {
			label := ""
			if first {
				label, first = "by hand", false
			}
			fmt.Fprintf(w, "  %-15s %s\n", label, printable(l.Text))
			if l.Command != "" {
				fmt.Fprintf(w, "  %-15s   %s\n", "", printable(l.Command))
			}
		}
	}
	for _, rs := range r.Restarts {
		switch rs.Kind {
		case RestartShell:
			fmt.Fprintf(w, "  new shell needed: %s\n", printable(rs.Reason))
		case RestartTerminal:
			fmt.Fprintf(w, "  new terminal window needed: %s\n", printable(rs.Reason))
		case RestartReboot:
			fmt.Fprintf(w, "  restart needed: %s\n", printable(rs.Reason))
		}
		if len(rs.Tools) > 0 {
			fmt.Fprintf(w, "    not on this PATH yet: %s\n", printable(strings.Join(rs.Tools, ", ")))
		}
	}
	if !r.Plan && env.ProcessElevated() && len(names(r.Entries, is(Done))) > 0 {
		fmt.Fprintf(w, "  note: what this run changed was done with %s rights; files it created may belong to that account. Check their owner.\n", strings.TrimPrefix(adminWord(env), "runs as "))
	}
	if r.Interrupted {
		fmt.Fprintln(w, "  Interrupted: steps not started were left as they are.")
	}
	fmt.Fprintf(w, "  Run again any time: %s\n", printable(command))
}
