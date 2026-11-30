package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// Options is everything Run needs. The command fills it from flags.
type Options struct {
	// Steps to run, in run order (Registry.Select).
	Steps []Step
	Env   *Env
	// In is stdin: read by the attended asker and given to operations as
	// IO.In in attended runs. Unattended runs never read it.
	In *os.File
	// Out is stdout: it carries only the --plan report. Err is stderr:
	// everything else (questions, previews, child output, the summary). In
	// production Err is the os.Stderr *os.File itself.
	Out, Err io.Writer
	// Terminal: stdin and stderr are both terminals (prompt.IsTerminal). An
	// attended run without it is refused.
	Terminal bool
	// Asker replaces the asker the runner builds (tests only).
	Asker Asker
	// Input is the one line reader of In for the whole run: the attended
	// asker reads its answers through it, and Secret must read through the
	// same Reader (prompt.NewSecretReader(Input, ...)), so that no typed or
	// buffered byte is lost or read twice between a question and a hidden
	// answer (a byte a cancelled read returns late is kept by that Reader).
	// It must read In; nil: the runner makes one from In.
	Input *prompt.Reader
	// Secret reads hidden input in attended runs; nil: Secret questions
	// need a person.
	Secret SecretReader
	// Signals replaces the OS signals (tests); nil: the runner subscribes to
	// Ctrl-C (and SIGTERM, SIGHUP on Unix) for the whole run.
	Signals <-chan os.Signal
	// Exit ends the process at a second signal; nil: os.Exit.
	Exit func(code int)
	// BeforeExit runs right before Exit at a second signal (restore the
	// terminal, for example).
	BeforeExit func()
	// Command is how the summary names the wizard; "" = "envmgr setup".
	Command string
}

type runMode int

const (
	attended runMode = iota
	unattendedMode
	planMode
)

type runner struct {
	o       Options
	env     *Env
	mode    runMode
	errw    *syncWriter
	out     io.Writer // where the report goes: stderr, or stdout for --plan
	asker   Asker
	sig     *signals
	rep     *Report
	command string
	// blockedElevated: --yes in an elevated Windows process without
	// --allow-elevated: nothing may be changed (section 7).
	blockedElevated bool
}

// refuse is exit code 2 with a message main prints.
func refuse(msg string) (*Report, error) {
	return &Report{Code: exitcode.Refused}, exitcode.New(exitcode.Refused, errors.New(msg))
}

// Run runs the wizard (plan section 3.6). It returns the report and nil when
// the exit code is 0, else an *exitcode.Error: with a message for a refusal
// (code 2, printed by main), with no message otherwise (the report was
// printed).
func Run(ctx context.Context, o Options) (*Report, error) {
	env := o.Env
	if env == nil {
		env = &Env{}
	}
	if o.Err == nil {
		o.Err = io.Discard
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	r := &runner{o: o, env: env, errw: &syncWriter{w: o.Err}, command: o.Command}
	if r.command == "" {
		r.command = "envmgr setup"
	}
	switch {
	case env.PlanOnly:
		r.mode = planMode
	case env.Unattended:
		r.mode = unattendedMode
	default:
		r.mode = attended
	}
	r.rep = &Report{Plan: r.mode == planMode}

	// 1. Refuse early (code 2).
	if p := env.Machine.Privilege; p.Root && p.SudoUser != "" {
		return refuse(fmt.Sprintf("envmgr setup does not run through sudo: files in your home would become root's. Run it as %s, without sudo.", printable(p.SudoUser)))
	}
	if r.mode == attended && (!o.Terminal || o.In == nil) {
		return refuse("envmgr setup asks questions and needs a terminal (stdin and stderr). Run `envmgr setup --plan` to see what it would do, or `envmgr setup --yes` with flags to run without questions.")
	}
	if o.Input != nil && o.Input.File() != o.In {
		// Two readers of one input could each take bytes meant for the other.
		return &Report{Code: exitcode.Failed}, exitcode.New(exitcode.Failed, errors.New("internal error: the setup line reader does not read stdin"))
	}
	r.blockedElevated = env.ElevatedWindows() && r.mode == unattendedMode && !env.AllowElevated
	canWrite := r.mode != planMode && !r.blockedElevated

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	exit := o.Exit
	if exit == nil {
		exit = os.Exit
	}
	r.sig = startSignals(o.Signals, cancel, r.errw, exit, o.BeforeExit)
	defer r.sig.stop()

	if canWrite {
		dir := ""
		if env.Store != nil {
			dir = env.Store.Dir
		}
		unlock, err := Lock(dir)
		if err != nil {
			return refuse(printable(err.Error()))
		}
		defer unlock()
	}

	r.out = r.errw
	if r.mode == planMode {
		r.out = o.Out
	}
	r.asker = o.Asker
	if r.asker == nil {
		switch r.mode {
		case attended:
			in := o.Input
			if in == nil {
				in = prompt.NewReader(o.In)
			}
			r.asker = NewTerminalAsker(in, r.errw, o.Secret)
		default:
			r.asker = NewFlagAsker(env.Inputs.Answers, r.mode == planMode)
		}
	}

	r.notes()
	entries := make([]Entry, len(o.Steps))
	for i, s := range o.Steps {
		entries[i] = Entry{ID: s.ID(), Title: s.Title()}
	}
	r.rep.Entries = entries

	r.askElevatedPrograms(runCtx)
	if !r.rep.Quit && runCtx.Err() == nil {
		r.overview(runCtx)
	}
	if r.mode == planMode {
		r.plan(runCtx)
	} else {
		r.steps(runCtx)
	}
	return r.finish()
}

// notes prints the privilege warnings on stderr.
func (r *runner) notes() {
	env := r.env
	if p := env.Machine.Privilege; p.Root && p.SudoUser == "" {
		fmt.Fprintln(r.errw, "Note: envmgr runs as root (no sudo). What it creates belongs to root.")
	}
	if env.ElevatedWindows() {
		fmt.Fprintln(r.errw, "Note: this process runs as administrator; everything envmgr does here runs as administrator. A normal (not elevated) terminal is the better place for envmgr setup.")
	}
	if r.blockedElevated {
		fmt.Fprintln(r.errw, "--yes in an elevated process needs --allow-elevated: nothing will be changed; what would be is listed as needing a person.")
	}
}

// programs lists, sorted and once each, what the steps declare they run.
func programs(steps []Step) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range steps {
		pu, ok := s.(ProgramUser)
		if !ok {
			continue
		}
		for _, p := range pu.Programs() {
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// askElevatedPrograms: in an elevated Windows process, nothing found through
// PATH or in a user-writable folder runs before a yes (section 7). One
// question lists those programs; --yes answers yes only with
// --allow-elevated; --plan answers no.
func (r *runner) askElevatedPrograms(ctx context.Context) {
	if !r.env.ElevatedWindows() {
		return
	}
	progs := programs(r.o.Steps)
	if len(progs) == 0 {
		return
	}
	allowed := false
	switch r.mode {
	case planMode:
	case unattendedMode:
		allowed = r.env.AllowElevated
	default:
		list := make([]string, len(progs))
		for i, p := range progs {
			list[i] = printable(p)
		}
		q := Question{
			ID:   "setup.elevated.programs",
			Text: "This process runs as administrator. Let envmgr run " + strings.Join(list, ", ") + " as administrator to check this machine?",
		}
		ok, err := r.asker.Confirm(ctx, q)
		switch {
		case ctx.Err() != nil:
		case errors.Is(err, ErrQuit):
			r.rep.Quit = true
		case err == nil:
			allowed = ok
		}
	}
	r.env.ProgramsNotAllowed = !allowed
	if !allowed && !r.rep.Quit && ctx.Err() == nil {
		fmt.Fprintf(r.errw, "Not run as administrator: %s. Their states show as unknown.\n", printable(strings.Join(progs, ", ")))
	}
}

// overview detects every selected step once and prints the check report
// and the table.
func (r *runner) overview(ctx context.Context) {
	for i, s := range r.o.Steps {
		if ctx.Err() != nil {
			return
		}
		st, err := s.Detect(ctx, r.env)
		r.rep.Entries[i].Status, r.rep.Entries[i].DetectErr = st, err
	}
	var table []Entry
	for _, e := range r.rep.Entries {
		if e.ID == IDCheck {
			writeCheck(r.out, e)
			continue
		}
		table = append(table, e)
	}
	writeTable(r.out, table)
}

// classify sets the outcome for an error from Prepare or an Asker.
func (r *runner) classify(ctx context.Context, err error, e *Entry) {
	var pn *PersonNeeded
	switch {
	case ctx.Err() != nil, errors.Is(err, prompt.ErrInterrupted):
		// The hidden reader sees Ctrl-C itself, maybe a moment before the
		// runner cancels the run.
		e.Outcome, e.Reason = Interrupted, "interrupted"
	case errors.Is(err, ErrQuit):
		e.Outcome, e.Reason = Skipped, "you chose to quit"
		r.rep.Quit = true
	case errors.Is(err, ErrAlreadyDone):
		e.Outcome, e.Reason = AlreadyDone, ""
		if err.Error() != ErrAlreadyDone.Error() {
			e.Reason = err.Error()
		}
	case errors.Is(err, ErrSkip):
		e.Outcome, e.Reason = Skipped, ""
		if err.Error() != ErrSkip.Error() {
			e.Reason = err.Error()
		}
	case errors.As(err, &pn):
		e.Outcome, e.Reason = NeedsPerson, pn.Reason
		e.Leftovers = append(e.Leftovers, pn.Leftovers...)
	default:
		e.Outcome, e.Reason = Failed, err.Error()
	}
}

// fromFindings turns the findings with a fix into leftovers.
func fromFindings(st Status) []Leftover {
	var l []Leftover
	for _, f := range st.Findings {
		if f.Fix == "" || f.State == StateDone || f.State == StateNotApplicable {
			continue
		}
		text := f.Item
		if f.Detail != "" {
			text += ": " + f.Detail
		}
		l = append(l, Leftover{Text: text, Command: f.Fix})
	}
	return l
}

// isNilValue reports whether v is an interface holding a nil pointer (or
// another nil value of a reference kind): a typed-nil Operation.
func isNilValue(v any) bool {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return rv.IsNil()
	}
	return false
}

// checkPreview returns why a preview may not be shown and run, or "". An
// operation always previews at least one action: "nothing to do" is a nil
// Operation (section 3.6), and Run applies the preview and nothing else. An
// elevated action shows what really runs (section 3.6), except when the
// process itself is elevated and envmgr does the work (inherited rights,
// section 7).
func (r *runner) checkPreview(acts []Action) string {
	if len(acts) == 0 {
		return "the step's operation previews no action"
	}
	if !elevatedFirst(acts) {
		return "the step lists an elevated action after a normal one"
	}
	for _, a := range acts {
		if a.Elevated && len(a.Runs) == 0 && !r.env.ProcessElevated() {
			return "the elevated action " + strconv.Quote(a.Summary) + " does not say what really runs"
		}
	}
	return ""
}

func elevatedFirst(acts []Action) bool {
	normal := false
	for _, a := range acts {
		if a.Elevated && normal {
			return false
		}
		if !a.Elevated {
			normal = true
		}
	}
	return true
}

// prepare runs the part shared by --plan and a real run: state checks and
// Prepare. It returns the operation to preview, or nil when the entry's
// outcome is already set.
func (r *runner) prepare(ctx context.Context, s Step, e *Entry) Operation {
	if e.DetectErr != nil {
		if ctx.Err() != nil {
			e.Outcome, e.Reason = Interrupted, "interrupted"
			return nil
		}
		e.Outcome, e.Reason = Failed, "detecting failed: "+e.DetectErr.Error()
		return nil
	}
	switch e.Status.State {
	case StateNotApplicable:
		e.Outcome, e.Reason = NotNeeded, e.Status.Summary
		return nil
	case StateBlocked:
		e.Outcome, e.Reason = NeedsPerson, "blocked: "+e.Status.Summary
		e.Leftovers = append(e.Leftovers, fromFindings(e.Status)...)
		return nil
	}
	if ctx.Err() != nil {
		// The signal landed during Detect: start nothing more.
		e.Outcome, e.Reason = Interrupted, "not started: interrupted"
		return nil
	}
	op, err := s.Prepare(ctx, r.env, e.Status, r.asker)
	if err != nil {
		r.classify(ctx, err, e)
		return nil
	}
	if ctx.Err() != nil {
		e.Outcome, e.Reason = Interrupted, "interrupted"
		return nil
	}
	if op != nil && isNilValue(op) {
		e.Outcome, e.Reason = Failed, fmt.Sprintf("internal error: the step returned a nil %T as its operation", op)
		return nil
	}
	if op == nil {
		if e.Status.State == StateDone {
			e.Outcome = AlreadyDone
		} else {
			e.Outcome, e.Reason = NeedsPerson, e.Status.Summary
			e.Leftovers = append(e.Leftovers, fromFindings(e.Status)...)
		}
		return nil
	}
	acts := op.Preview()
	if reason := r.checkPreview(acts); reason != "" {
		closeOp(op)
		e.Outcome, e.Reason = Failed, "internal error: "+reason
		return nil
	}
	e.Planned = acts
	return op
}

// closeOp releases what an operation holds (Closer), once the runner is done
// with it.
func closeOp(op Operation) {
	if c, ok := op.(Closer); ok {
		_ = c.Close()
	}
}

// plan computes the --plan report: Prepare with the plan asker, previews,
// never Run.
func (r *runner) plan(ctx context.Context) {
	n := r.countSteps()
	k := 0
	for i, s := range r.o.Steps {
		e := &r.rep.Entries[i]
		if r.rep.Quit {
			e.Outcome, e.Reason = Skipped, "not reached: you chose to quit"
			continue
		}
		if ctx.Err() != nil {
			e.Outcome, e.Reason = Interrupted, "not checked: interrupted"
			continue
		}
		if s.ID() != IDCheck {
			k++
			fmt.Fprintf(r.out, "[%d/%d] %s\n", k, n, printable(s.Title()))
			writeFindings(r.out, e.Status)
		}
		op := r.prepare(ctx, s, e)
		if op == nil {
			if s.ID() != IDCheck {
				r.writeOutcome(e)
				fmt.Fprintln(r.out)
			}
			continue
		}
		writePreview(r.out, r.env, e.Planned)
		q := r.confirmation(op)
		closeOp(op)
		fmt.Fprintf(r.out, "  Would ask: %s\n", printable(q.Text))
		e.Outcome, e.Reason = Skipped, "--plan: not run"
		fmt.Fprintln(r.out)
	}
}

func (r *runner) countSteps() int {
	n := 0
	for _, s := range r.o.Steps {
		if s.ID() != IDCheck {
			n++
		}
	}
	return n
}

// confirmation is the operation's question with the elevated rules applied.
func (r *runner) confirmation(op Operation) Question {
	q := op.Confirmation()
	if strings.TrimSpace(q.Text) == "" {
		q.Text = "Continue?"
	}
	if r.env.ElevatedWindows() {
		q.Unattended = q.Unattended && r.env.AllowElevated
		q.Text = "Everything listed runs as administrator (a normal terminal is the safer place). " + q.Text
	}
	return q
}

// steps is a real run (attended or --yes).
func (r *runner) steps(ctx context.Context) {
	n := r.countSteps()
	k := 0
	for i, s := range r.o.Steps {
		e := &r.rep.Entries[i]
		if r.rep.Quit {
			// The step that quit has its outcome already; these were not reached.
			e.Outcome, e.Reason = Skipped, "not reached: you chose to quit"
			continue
		}
		if ctx.Err() != nil {
			e.Outcome, e.Reason = Interrupted, "not started: interrupted"
			continue
		}
		isCheck := s.ID() == IDCheck
		if !isCheck {
			k++
			fmt.Fprintf(r.out, "[%d/%d] %s\n", k, n, printable(s.Title()))
			// Detect again: an earlier step or the user may have changed things.
			st, err := s.Detect(ctx, r.env)
			e.Status, e.DetectErr = st, err
			writeFindings(r.out, st)
		}
		r.runStep(ctx, s, e)
		if !isCheck || e.Outcome != AlreadyDone {
			r.writeOutcome(e)
			fmt.Fprintln(r.out)
		}
	}
}

func (r *runner) runStep(ctx context.Context, s Step, e *Entry) {
	op := r.prepare(ctx, s, e)
	if op == nil {
		return
	}
	defer closeOp(op)
	writePreview(r.out, r.env, e.Planned)
	if r.blockedElevated {
		e.Outcome, e.Reason = NeedsPerson, "--yes in an elevated process needs --allow-elevated"
		return
	}
	q := r.confirmation(op)
	ok, err := r.asker.Confirm(ctx, q)
	if err != nil {
		r.classify(ctx, err, e)
		return
	}
	if ctx.Err() != nil {
		e.Outcome, e.Reason = Interrupted, "interrupted before it started"
		return
	}
	if !ok {
		e.Outcome, e.Reason = Skipped, "you said no"
		return
	}
	res := r.runOp(ctx, op)
	e.Ran = true
	e.Outcome, e.Reason = r.runOutcome(res)
	e.Changed = res.Changed
	e.Leftovers = append(e.Leftovers, res.Leftovers...)
	r.env.Restarts = append(r.env.Restarts, res.Restarts...)
	r.rep.Restarts = append(r.rep.Restarts, res.Restarts...)
}

// runOp calls op.Run. Every hold the operation took and did not release is
// released when Run returns (a panic included): a forgotten release must not
// block the second Ctrl-C for the rest of the run.
func (r *runner) runOp(ctx context.Context, op Operation) Result {
	var mu sync.Mutex
	var releases []func()
	hold := func(reason string) func() {
		release := r.sig.hold(reason)
		mu.Lock()
		releases = append(releases, release)
		mu.Unlock()
		return release
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, release := range releases {
			release()
		}
	}()
	term := IO{Out: r.o.Err, Err: r.o.Err, Unattended: r.mode == unattendedMode, Hold: hold}
	if r.mode == attended {
		term.In = r.o.In
	}
	return op.Run(ctx, term)
}

// runOutcome maps a Result to the entry's outcome and reason. An outcome the
// runner does not know is a failure. An error with Done, AlreadyDone or
// NotNeeded is a failure. Skipped with an error is a failure too, unless the
// error is ErrSkip (skipped by choice, exit code 0, section 2) or ErrQuit
// (the person quit: the run stops, section 2); any other error means the step
// did not do what it previewed, which only "failed" reports truthfully.
func (r *runner) runOutcome(res Result) (Outcome, string) {
	out, reason := res.Outcome, ""
	if res.Err != nil {
		reason = res.Err.Error()
	}
	switch out {
	case Done, AlreadyDone, NotNeeded:
		if res.Err != nil {
			out = Failed
		}
	case Skipped:
		switch {
		case res.Err == nil, errors.Is(res.Err, ErrSkip):
		case errors.Is(res.Err, ErrQuit):
			reason = "you chose to quit"
			r.rep.Quit = true
		default:
			out = Failed
		}
	case Failed, NeedsPerson:
	case Interrupted:
		if reason == "" {
			reason = "interrupted"
		}
	default:
		out = Failed
		reason = fmt.Sprintf("internal error: the step returned an unknown outcome %d", int(res.Outcome))
		if res.Err != nil {
			reason += ": " + res.Err.Error()
		}
	}
	return out, reason
}

func (r *runner) writeOutcome(e *Entry) {
	word := e.Outcome.String()
	if r.rep.Plan && e.Outcome == Skipped && e.Planned != nil {
		word = "to do"
	}
	if e.Reason != "" {
		fmt.Fprintf(r.out, "  %s: %s\n", word, printable(e.Reason))
	} else {
		fmt.Fprintf(r.out, "  %s\n", word)
	}
	for _, c := range e.Changed {
		fmt.Fprintf(r.out, "    changed %s\n", printable(c))
	}
}

func (r *runner) finish() (*Report, error) {
	if r.sig.received() > 0 {
		r.rep.Interrupted = true
	}
	r.rep.Code = r.rep.exitCode()
	writeSummary(r.out, r.env, r.rep, r.command)
	if r.rep.Code == exitcode.OK {
		return r.rep, nil
	}
	return r.rep, exitcode.New(r.rep.Code, nil)
}
