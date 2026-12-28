package installcmd

// `envmgr packages pending` (admin panel phase F, section 5 of
// .claude/plans/admin-panel-phase-F.md): the package requests a parent sent
// to this machine, and the only way any of them is ever installed.
//
//   - `pending [--json]` lists the open requests after the store sweep;
//   - `pending show <id>` shows one stored request and the plan summary the
//     agent computed (the store keeps no command lines);
//   - `pending reject <id>` asks, then rejects;
//   - `pending approve <id> [--pause]` re-plans the request here, attended,
//     shows the full review of `envmgr packages install`, asks, and runs only
//     what it showed, only when the plan is the one the agent computed and the
//     parent acknowledged.
//
// The approval takes no engine flag (no --yes, --expect-plan, agreements,
// repository keys, elevation, refresh, file, catalog or manager): it plans
// with remoteplan.RequestFor of the stored spec and the zero install.Options,
// never records an approval and never remembers groups, so a remote request
// never widens a later run. It refuses to run as root, under sudo or in an
// elevated Windows terminal. Every change of a request goes through
// pkgrequest.Store.Update, and the run lock is held from the moment it is
// taken until the final state is stored.
//
// Output: only `pending` and `pending --json` write to stdout; everything
// else envmgr says goes to stderr (installers keep the terminal, as with
// `packages install`). Text a parent supplied (its label, requestedBy) is
// printed through prompt.Printable.

import (
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/filelock"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/remoteplan"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/spf13/cobra"
)

// pendingDeps is what the pending commands take from the machine besides the
// install command's deps (the same service, engine host, terminal, input,
// question and signals); tests replace it.
type pendingDeps struct {
	deps
	// agentDir is the agent folder (remote.AgentDir): parent.json, the request
	// store and the run lock.
	agentDir func() (string, error)
	// now is the clock of the request store (nil: time.Now).
	now func() time.Time
	// pause waits for Enter (approve --pause).
	pause func(w io.Writer)
	// runLockWait is how long approve retries the run lock
	// (pkgrequest.RunLockWait when zero).
	runLockWait time.Duration
	// afterRunLock (tests) runs right after approve took the run lock, before
	// its first check of the request (step 4).
	afterRunLock func()
}

func pendingDepsFor(d deps) pendingDeps {
	return pendingDeps{
		deps:     d,
		agentDir: remote.AgentDir,
		now:      time.Now,
		pause: func(w io.Writer) {
			fmt.Fprint(w, "Press Enter to close this window. ")
			r := prompt.NewReader(os.Stdin)
			_, _ = r.DiscardTypedAhead()
			_, _ = r.ReadLine(gocontext.Background())
		},
	}
}

type pendingCmd struct{ d pendingDeps }

const pendingLong = `Package requests a parent sent to this machine (` + "`envmgr agent allow packages`" + `).
A parent can only ask: the agent plans the request with read-only questions
to the package managers, and nothing is installed until you approve it here,
in a terminal, with ` + "`envmgr packages pending approve <id>`" + `.

  envmgr packages pending                 # the open requests
  envmgr packages pending show <id>       # one request and its plan summary
  envmgr packages pending approve <id>    # the full review, then the question
  envmgr packages pending reject <id>     # reject it (asks first)

An id is the full id or its first 8 characters or more. Only this list
(and --json) is written to stdout.`

const approveLong = `Review a package request a parent sent and install it if you answer yes.

envmgr plans the request again here, with your terminal's environment, and
compares the plan with the one the agent computed and the parent saw. When it
differs (a package became present, a manager appeared or went, the package
file or PATH changed) nothing runs and the request ends "plan_changed"; you
can still install it yourself with ` + "`envmgr packages install`" + `. Otherwise it shows the
full review of ` + "`envmgr packages install`" + ` (every command, elevated ones first) and
asks; the answer is no unless you type y. "n" rejects the request; "q", the
end of input and Ctrl-C leave it waiting.

Run it as yourself in a normal terminal: it refuses to run as root, under sudo
or in an elevated Windows terminal. sudo asks for your password itself where a
step needs it (Unix); on Windows nothing is elevated, so choco items are left
for you to install with ` + "`envmgr packages install`" + ` in an elevated terminal.

There is no --yes and no other install flag: approvals and remembered groups
are never written by a request. --pause waits for Enter before exiting, after
any outcome or error, a mistyped command line included (the console the tray
opens uses it).

Exit codes: 0 installed (or rejected), 1 a failure, a changed plan or no
answer, 2 refused before anything ran, 3 something needs you, 130
interrupted.`

// attachPending builds `envmgr packages pending` and its subcommands and
// attaches them to parent (the packages command).
func attachPending(parent *cobra.Command, d pendingDeps) *cobra.Command {
	c := &pendingCmd{d: d}
	var asJSON, pause bool
	list := &cobra.Command{
		Use:           "pending",
		Short:         "Package requests from the parent: list, show, approve or reject them here",
		Long:          pendingLong,
		Args:          noSubcommand,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, _ []string) error { return c.list(cmd, asJSON) },
	}
	list.Flags().BoolVar(&asJSON, "json", false, "print the open requests as JSON on stdout")
	show := &cobra.Command{
		Use:           "show <id>",
		Short:         "Show a package request and the plan summary the agent computed",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, args []string) error { return c.show(cmd, args[0]) },
	}
	reject := &cobra.Command{
		Use:           "reject <id>",
		Short:         "Reject a package request (asks first; the answer is no unless you type y)",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, args []string) error { return c.reject(cmd, args[0]) },
	}
	approve := &cobra.Command{
		Use:   "approve <id>",
		Short: "Review a package request in full and install it if you answer yes",
		Long:  approveLong,
		// The flags and the argument are checked in RunE, not by cobra, so
		// --pause also holds the console open on a mistyped command line
		// (an unknown flag, a missing or extra argument); the flag set stays
		// --pause and help.
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		SilenceUsage:       true,
		SilenceErrors:      true,
		RunE: func(cmd *cobra.Command, raw []string) error {
			id, help, err := approveArgs(cmd, raw)
			if help {
				return cmd.Help()
			}
			if err == nil {
				err = c.approve(cmd, id)
			} else {
				// The line did not parse (or the flag set stopped part way):
				// --pause anywhere in it still counts, the last one winning
				// as in pflag.
				pause = pauseAsked(raw)
			}
			if !pause || c.d.pause == nil {
				return err
			}
			// The window closes when envmgr exits: the error is printed now,
			// before the wait, and not again by main (the exit code stays).
			if err != nil {
				exitcode.Report(cmd.ErrOrStderr(), err)
				err = exitcode.New(exitcode.Code(err), nil)
			}
			c.d.pause(cmd.ErrOrStderr())
			return err
		},
	}
	approve.Flags().BoolVar(&pause, "pause", false, "wait for Enter before exiting (for a console window opened for this)")
	for _, sub := range []*cobra.Command{show, approve, reject} {
		sub.ValidArgsFunction = complete.Names(0, c.openIDs)
	}
	list.AddCommand(show, approve, reject)
	parent.AddCommand(list)
	return list
}

// approveArgs parses the command line of `pending approve` (cobra leaves it
// whole: DisableFlagParsing) the way cobra would: the flag set is --pause and
// help, a flag error goes through the command's flag error func (a refusal
// under `envmgr packages`), and exactly one argument, the id, is taken. help
// is true for --help or -h.
func approveArgs(cmd *cobra.Command, raw []string) (id string, help bool, err error) {
	fs := cmd.Flags()
	if err := fs.Parse(raw); err != nil {
		return "", false, cmd.FlagErrorFunc()(cmd, err)
	}
	if h, _ := fs.GetBool("help"); h {
		return "", true, nil
	}
	args := fs.Args()
	if len(args) != 1 {
		return "", false, refusef("accepts 1 arg(s), received %d (see %s --help)", len(args), cmd.CommandPath())
	}
	return args[0], false, nil
}

// pauseAsked reports whether a command line that did not parse asks for
// --pause before any "--": the console the tray opened then waits with the
// error shown. As pflag does, the last --pause or --pause=<bool> wins
// (--pause=false after --pause does not pause, --pause after --pause=false
// does); a --pause=<value> that is not a bool changes nothing.
func pauseAsked(raw []string) bool {
	pause := false
	for _, a := range raw {
		switch {
		case a == "--":
			return pause
		case a == "--pause":
			pause = true
		case strings.HasPrefix(a, "--pause="):
			if v, err := strconv.ParseBool(strings.TrimPrefix(a, "--pause=")); err == nil {
				pause = v
			}
		}
	}
	return pause
}

// openIDs lists the ids of the open requests for shell completion. It only
// reads the store.
func (c *pendingCmd) openIDs(*cobra.Command, []string) []string {
	dir, err := c.dir()
	if err != nil {
		return nil
	}
	recs, err := c.store(dir).List()
	if err != nil {
		return nil
	}
	var ids []string
	for _, r := range recs {
		if pkgrequest.IsOpen(r.State) {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// noSubcommand refuses an argument to `pending`: it is a mistyped
// subcommand.
func noSubcommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return refusef("unknown command %q for %q\nRun '%s --help' for usage.", printable(args[0]), cmd.CommandPath(), cmd.CommandPath())
}

// store is the request store of the agent folder dir, on the injected clock.
func (c *pendingCmd) store(dir string) *pkgrequest.Store {
	s := remote.PackagesStore(dir)
	if c.d.now != nil {
		s.Now = c.d.now
	}
	return s
}

func (c *pendingCmd) clock() time.Time {
	if c.d.now != nil {
		return c.d.now()
	}
	return time.Now()
}

func (c *pendingCmd) dir() (string, error) {
	if c.d.agentDir == nil {
		return "", errors.New("the agent folder is not known")
	}
	dir, err := c.d.agentDir()
	if err != nil {
		return "", failed(err)
	}
	return dir, nil
}

// parentLabel is the label of the parent this machine is bound to, escaped;
// "" with no binding or one that cannot be read.
func parentLabel(dir string) string {
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return ""
	}
	return `"` + printable(b.Parent) + `"`
}

// ---------------------------------------------------------------------------
// pending (the list)

// pendingListJSON is `pending --json` (version 1): the open requests, oldest
// first. Every string in it was checked by the store (ids, names, states,
// requestedBy); the parent's label is not in it.
type pendingListJSON struct {
	Version  int               `json:"version"`
	Requests []pendingItemJSON `json:"requests"`
}

type pendingItemJSON struct {
	ID            string    `json:"id"`
	State         string    `json:"state"`
	PackageGroups []string  `json:"packageGroups,omitempty"`
	PackageNames  []string  `json:"packageNames,omitempty"`
	RequestedBy   string    `json:"requestedBy"`
	ReceivedAt    time.Time `json:"receivedAt"`
	ExpiresAt     time.Time `json:"expiresAt"`
	PlanID        string    `json:"planId,omitempty"`
	// PlanAcknowledged: the parent took the plan, so the request can be
	// approved.
	PlanAcknowledged bool `json:"planAcknowledged"`
}

// list is `envmgr packages pending`: one sweep of the store (expiry, the
// binding check, the run-lock probe), then the open requests. It needs no
// terminal.
func (c *pendingCmd) list(cmd *cobra.Command, asJSON bool) error {
	dir, err := c.dir()
	if err != nil {
		return err
	}
	var open []pkgrequest.Record
	err = c.store(dir).Update(func(recs []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		open = nil
		for _, r := range recs {
			if pkgrequest.IsOpen(r.State) {
				open = append(open, r)
			}
		}
		return recs, nil
	})
	if err != nil {
		return failed(err)
	}
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if asJSON {
		doc := pendingListJSON{Version: 1, Requests: []pendingItemJSON{}}
		for _, r := range open {
			it := pendingItemJSON{ID: r.ID, State: r.State, PackageGroups: r.Spec.Groups, PackageNames: r.Spec.Names,
				RequestedBy: r.RequestedBy, ReceivedAt: r.ReceivedAt, ExpiresAt: r.ExpiresAt, PlanAcknowledged: acknowledged(r)}
			if r.Plan != nil {
				it.PlanID = r.Plan.PlanID
			}
			doc.Requests = append(doc.Requests, it)
		}
		return failed(writeJSON(stdout, doc))
	}
	var b strings.Builder
	label := parentLabel(dir)
	if len(open) == 0 {
		if label == "" {
			b.WriteString("No open package requests on this machine.\n")
		} else {
			fmt.Fprintf(&b, "No open package requests from parent %s on this machine.\n", label)
		}
		_, err := io.WriteString(stdout, b.String())
		return failed(err)
	}
	if label != "" {
		fmt.Fprintf(&b, "Package requests from parent %s:\n", label)
	}
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tREQUESTED BY\tRECEIVED\tEXPIRES\tASKS FOR")
	for _, r := range open {
		state := r.State
		if r.State == pkgrequest.StateAwaitingApproval && !acknowledged(r) {
			state += " (parent has not seen the plan yet)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.ID[:8], state, printable(r.RequestedBy),
			localTime(r.ReceivedAt), localTime(r.ExpiresAt), specText(r.Spec))
	}
	_ = tw.Flush()
	if _, err := io.WriteString(stdout, b.String()); err != nil {
		return failed(err)
	}
	fmt.Fprintln(stderr, "Review one with `envmgr packages pending approve <id>`; nothing is installed until you answer yes there.")
	return nil
}

// acknowledged reports whether the parent took the record's plan (decision
// 13): a plan is stored and the hub acknowledged a report at or after it.
func acknowledged(r pkgrequest.Record) bool {
	return r.PlannedRev > 0 && r.ReportedRev >= r.PlannedRev
}

func localTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// specText is what a request asks for, for a person: "groups a, b" or
// "packages git, jq". The names were checked by the store (pkgid.ValidName).
func specText(s pkgrequest.Spec) string {
	if len(s.Groups) > 0 {
		return "groups " + strings.Join(s.Groups, ", ")
	}
	return "packages " + strings.Join(s.Names, ", ")
}

// installHint is the command a person runs to install the request
// themselves.
func installHint(s pkgrequest.Spec) string {
	if len(s.Groups) > 0 {
		return "envmgr packages install --group " + strings.Join(s.Groups, " --group ")
	}
	return "envmgr packages install " + strings.Join(s.Names, " ")
}

// ---------------------------------------------------------------------------
// ids

// minIDPrefix is the shortest id prefix the commands take.
const minIDPrefix = 8

// resolveID finds the request arg names in recs: its full id or a unique
// prefix of at least minIDPrefix lower-case hex digits.
func resolveID(recs []pkgrequest.Record, arg string) (pkgrequest.Record, error) {
	a := strings.ToLower(strings.TrimSpace(arg))
	if len(a) < minIDPrefix || len(a) > 32 || strings.Trim(a, "0123456789abcdef") != "" {
		return pkgrequest.Record{}, refusef("%q is not a request id: give the id `envmgr packages pending` shows (%d characters or more)", printable(arg), minIDPrefix)
	}
	var found []pkgrequest.Record
	for _, r := range recs {
		if strings.HasPrefix(r.ID, a) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return pkgrequest.Record{}, exitcode.New(exitcode.Failed, fmt.Errorf("no package request %s on this machine (`envmgr packages pending` lists them)", a))
	case 1:
		return found[0], nil
	}
	return pkgrequest.Record{}, refusef("%s matches %d package requests; give more of the id", a, len(found))
}

// read returns the stored records (no sweep, nothing written) and the one
// arg names.
func (c *pendingCmd) read(dir, arg string) (pkgrequest.Record, error) {
	recs, err := c.store(dir).List()
	if err != nil {
		return pkgrequest.Record{}, failed(err)
	}
	return resolveID(recs, arg)
}

// ---------------------------------------------------------------------------
// pending show

// show is `envmgr packages pending show <id>`: the stored record and the plan
// summary, on stderr. It writes nothing; a waiting request past its expiry
// shows as expired, as the next writer will record it.
func (c *pendingCmd) show(cmd *cobra.Command, arg string) error {
	dir, err := c.dir()
	if err != nil {
		return err
	}
	r, err := c.read(dir, arg)
	if err != nil {
		return err
	}
	state, reason := r.State, r.Reason
	if (state == pkgrequest.StatePlanning || state == pkgrequest.StateAwaitingApproval) && !c.clock().Before(r.ExpiresAt) {
		state, reason = pkgrequest.StateExpired, ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Package request %s\n", r.ID)
	if label := parentLabel(dir); label != "" {
		fmt.Fprintf(&b, "  parent:        %s\n", label)
	}
	fmt.Fprintf(&b, "  requested by:  %s (according to the parent)\n", printable(r.RequestedBy))
	fmt.Fprintf(&b, "  asks for:      %s\n", specText(r.Spec))
	fmt.Fprintf(&b, "  state:         %s: %s\n", state, pkgrequest.Message(state, reason))
	fmt.Fprintf(&b, "  received:      %s\n", localTime(r.ReceivedAt))
	fmt.Fprintf(&b, "  expires:       %s\n", localTime(r.ExpiresAt))
	if !r.ApprovedAt.IsZero() {
		fmt.Fprintf(&b, "  approved:      %s\n", localTime(r.ApprovedAt))
	}
	if r.Plan != nil {
		fmt.Fprintf(&b, "  plan id:       %s\n", r.Plan.PlanID)
		if !acknowledged(r) {
			b.WriteString("  The parent has not received this plan yet; it can be approved once it has.\n")
		}
		b.WriteString("Plan summary, as the agent computed it:\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, it := range r.Plan.Items {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", it.Name, it.Status, it.Manager, planItemNote(it))
		}
		_ = tw.Flush()
		s := r.Plan.Steps
		fmt.Fprintf(&b, "  %d install step(s)", s.Install)
		if s.SudoValidate {
			b.WriteString(", sudo asks first")
		}
		if s.Refresh {
			b.WriteString(", a package list refresh")
		}
		b.WriteString("\n")
	}
	if r.Result != nil {
		fmt.Fprintf(&b, "Result (exit code %d):\n", r.Result.ExitCode)
		for _, it := range r.Result.Items {
			fmt.Fprintf(&b, "  %-12s %s\n", it.Outcome, it.Name)
		}
	}
	fmt.Fprintf(&b, "Note: the full review, with every command, is shown by `envmgr packages pending approve %s` before it asks.\n", r.ID[:minIDPrefix])
	_, err = io.WriteString(cmd.ErrOrStderr(), b.String())
	return failed(err)
}

func planItemNote(it pkgrequest.PlanItem) string {
	var parts []string
	if it.ID != "" {
		parts = append(parts, it.ID)
	}
	if it.Bucket != "" {
		parts = append(parts, "bucket "+it.Bucket)
	}
	if it.Sudo {
		parts = append(parts, "through sudo")
	}
	return strings.Join(parts, ", ")
}

// ---------------------------------------------------------------------------
// pending reject

// reject is `envmgr packages pending reject <id>`: it needs a terminal, asks
// (default no), and on yes moves a planning or waiting request to rejected.
func (c *pendingCmd) reject(cmd *cobra.Command, arg string) error {
	if !c.d.terminal() {
		return refusef("envmgr packages pending reject asks first, so it needs a terminal on stdin and stderr: run this yourself in a terminal on this machine; nothing was changed")
	}
	dir, err := c.dir()
	if err != nil {
		return err
	}
	r, err := c.read(dir, arg)
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	if err := rejectable(r.State, r.Reason); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "Package request %s from parent %s, requested by %s (according to the parent): %s.\n",
		r.ID[:minIDPrefix], orUnknown(parentLabel(dir)), printable(r.RequestedBy), specText(r.Spec))
	ctx := ctxOf(cmd)
	if err := c.d.discard(stderr); err != nil {
		return refusef("%s; the question was not asked and nothing was changed", printable(err.Error()))
	}
	yes, err := c.d.confirm(ctx, stderr, "Reject this request?")
	switch {
	case ctx.Err() != nil || errors.Is(err, gocontext.Canceled):
		return exitcode.New(exitcode.Interrupted, errors.New("interrupted; the request was not changed"))
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		yes = false
	case err != nil:
		return failed(err)
	}
	if !yes {
		fmt.Fprintln(stderr, "Not rejected; the request was not changed.")
		return nil
	}
	var refusal error
	err = c.store(dir).Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := indexOf(recs, r.ID)
		if i < 0 {
			return nil, exitcode.New(exitcode.Failed, errors.New("the request is no longer stored on this machine; nothing was changed"))
		}
		if refusal = rejectable(recs[i].State, recs[i].Reason); refusal != nil {
			return recs, nil // the sweep's changes are still stored
		}
		closeAs(&recs[i], pkgrequest.StateRejected, "", now)
		return recs, nil
	})
	switch {
	case err != nil:
		return failed(err)
	case refusal != nil:
		return refusal
	}
	fmt.Fprintln(stderr, "Rejected; nothing was installed. The parent sees it when the agent reports.")
	return nil
}

// rejectable says why a request in state cannot be rejected, or nil.
func rejectable(state, reason string) error {
	switch {
	case state == pkgrequest.StatePlanning || state == pkgrequest.StateAwaitingApproval:
		return nil
	case state == pkgrequest.StateRunning:
		return refusef("the request is being installed; only the person in that terminal can stop it (Ctrl-C)")
	}
	return refusef("the request has already ended (%s: %s); nothing was changed", state, pkgrequest.Message(state, reason))
}

func orUnknown(label string) string {
	if label == "" {
		return "(not bound)"
	}
	return label
}

func indexOf(recs []pkgrequest.Record, id string) int {
	for i := range recs {
		if recs[i].ID == id {
			return i
		}
	}
	return -1
}

// closeAs moves r to state with reason at now: a change of what it reports,
// so its rev grows.
func closeAs(r *pkgrequest.Record, state, reason string, now time.Time) {
	r.State, r.Reason = state, reason
	r.Rev++
	r.FinishedAt = now
}

// ---------------------------------------------------------------------------
// pending approve

// The refusals of the approval's first steps (section 5, steps 1 and 2).
const (
	approveNoTerminal = "envmgr packages pending approve shows the full review and asks, and sudo and the package managers may ask too: run this yourself in a terminal on this machine; nothing was changed"
	approveRootUnix   = "run this as yourself in a normal terminal, not as root or with sudo; envmgr asks for sudo itself where a step needs it. Nothing was run, and the request still waits"
	approveElevated   = "run this in a normal (not elevated) terminal. Package requests never run as administrator, so choco items, which need it, are left for you: run `envmgr packages install` in an elevated terminal for them. Nothing was run, and the request still waits"
	approveRunLock    = "another approval is running on this machine; wait for it to end. Nothing was run, and the request still waits"
)

// approve is `envmgr packages pending approve <id>`, the steps of section 5.
func (c *pendingCmd) approve(cmd *cobra.Command, arg string) error {
	// 1. A terminal: the review is read and answered here.
	if !c.d.terminal() {
		return refusef("%s", approveNoTerminal)
	}
	svc, err := c.d.service()
	if err != nil {
		return failed(err)
	}
	ctx, cancel := gocontext.WithCancel(ctxOf(cmd))
	defer cancel()
	// 2. Never as root, under sudo or elevated (before anything is planned).
	if err := privilegeRefusal(ctx, svc); err != nil {
		return err
	}
	dir, err := c.dir()
	if err != nil {
		return err
	}
	r, err := c.read(dir, arg)
	if err != nil {
		return err
	}
	id := r.ID

	// 3. The run lock, held until the final state is stored.
	if _, err := os.Stat(dir); err != nil {
		return failed(errors.New("this machine has no agent folder, so it has no package requests"))
	}
	wait := c.d.runLockWait
	if wait == 0 {
		wait = pkgrequest.RunLockWait
	}
	unlock, err := filelock.TryLockFor(filepath.Join(dir, pkgrequest.RunLockFile), wait)
	switch {
	case errors.Is(err, filelock.ErrBusy):
		return refusef("%s", approveRunLock)
	case err != nil:
		return failed(errors.New("the package run lock cannot be taken"))
	}
	defer unlock()
	if c.d.afterRunLock != nil {
		c.d.afterRunLock()
	}

	stdout, stderr := lockedWriter(cmd.OutOrStdout()), lockedWriter(cmd.ErrOrStderr())
	st := c.store(dir)

	// 4. The request may be approved: waiting, not expired, this binding,
	// the packages allowance, the plan acknowledged by the parent.
	var refusal error
	var label string
	err = st.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := indexOf(recs, id)
		if i < 0 {
			refusal = exitcode.New(exitcode.Failed, errors.New("the request is no longer stored on this machine; nothing was run"))
			return recs, nil
		}
		r = recs[i]
		label, refusal = approvable(dir, r, now)
		return recs, nil // the sweep's changes are stored either way
	})
	switch {
	case err != nil:
		return failed(err)
	case refusal != nil:
		return refusal
	}

	// Ctrl-C is owned here from now on, as in `packages install`.
	sig := startSignals(c.d.signals, cancel, stderr, c.d.exit, c.d.handled)
	defer sig.stop()

	// 5. The same request, attended, with the review rules of `packages
	// install` first.
	req := remoteplan.RequestFor(r.Spec)
	pl, _, err := svc.Plan(ctx, req, manager.Mode{})
	if err != nil {
		return planErr(ctx, err)
	}
	if err := sudoRefusal(pl); err != nil {
		return err
	}
	p, err := c.d.host().Prepare(ctx, svc, req, install.Options{})
	if p != nil {
		defer p.Close()
	}
	if err != nil {
		switch install.ErrorCode(err) {
		case exitcode.Refused:
			return refusef("%s; nothing was run, and the request still waits", printable(err.Error()))
		case exitcode.Interrupted:
			return interrupted()
		}
		return planErr(ctx, err)
	}
	if ctx.Err() != nil {
		return interrupted()
	}

	// 6. Only the plan the agent computed and the parent saw.
	if p.ID() != r.Plan.PlanID {
		return c.planChanged(st, p, r, stderr)
	}

	// 7 and 8. Who asked, then the full review.
	fmt.Fprintf(stderr, "Package request from parent %s, requested by %s at %s, according to the parent: %s.\n",
		label, printable(r.RequestedBy), localTime(r.ReceivedAt), specText(r.Spec))
	fmt.Fprintln(stderr, "Nothing runs unless you answer yes here.")
	if err := p.WritePreview(stderr); err != nil {
		return failed(err)
	}

	// 9. The question, after typed-ahead input is thrown away.
	if err := c.d.discard(stderr); err != nil {
		return refusef("%s; the question was not asked, nothing was run, and the request still waits", printable(err.Error()))
	}
	yes, err := c.d.confirm(ctx, stderr, "Install these now?")
	switch {
	case ctx.Err() != nil || errors.Is(err, gocontext.Canceled):
		return exitcode.New(exitcode.Interrupted, errors.New("interrupted; nothing was installed, and the request still waits"))
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		return exitcode.New(exitcode.Failed, errors.New("no answer; nothing was installed, and the request still waits"))
	case err != nil:
		return failed(err)
	case !yes:
		return c.rejected(st, id, stderr)
	}

	// 10. Check everything again (a cancel, an expiry, a deny or a new
	// binding during the question wins), then running and approvedAt.
	// A refusal changes nothing of the request itself (a final record is
	// never touched); what the sweep closed meanwhile is stored.
	refusal = nil
	err = st.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := indexOf(recs, id)
		if i < 0 {
			refusal = exitcode.New(exitcode.Failed, errors.New("the request is no longer stored on this machine; nothing was run"))
			return recs, nil
		}
		if _, refusal = approvable(dir, recs[i], now); refusal != nil {
			return recs, nil
		}
		recs[i].State, recs[i].Reason = pkgrequest.StateRunning, ""
		recs[i].Rev++
		recs[i].ApprovedAt = now
		return recs, nil
	})
	switch {
	case err != nil:
		return failed(err)
	case refusal != nil:
		return refusal
	}

	// 11. The run, exactly as `packages install` runs it.
	term := install.Terminal{In: c.d.stdin(), Out: stdout, Err: stderr, Hold: sig.hold}
	rep := p.Run(ctx, term)
	code := rep.ExitCode()

	// 12. The final state and the result, stored before the run lock goes.
	state, reason, resCode := finalState(code)
	result := runResult(rep, resCode)
	werr := st.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := indexOf(recs, id)
		if i < 0 || recs[i].State != pkgrequest.StateRunning {
			return nil, errors.New("the request is no longer recorded as running")
		}
		closeAs(&recs[i], state, reason, now)
		recs[i].Result = result
		return recs, nil
	})
	_ = rep.WriteSummary(stderr)
	if werr != nil {
		warn(stderr, "the result could not be recorded ("+werr.Error()+"); the parent will see the install as stopped without a result")
	} else {
		fmt.Fprintf(stderr, "Recorded: %s. The parent sees it when the agent reports.\n", pkgrequest.Message(state, reason))
	}
	if code != exitcode.OK {
		return exitcode.New(code, nil)
	}
	return nil
}

// privilegeRefusal refuses an approval as root, under sudo or in an elevated
// Windows terminal (decision 7), from the service's description of this
// machine (no process is started). Exit 2, the request untouched.
func privilegeRefusal(ctx gocontext.Context, svc *ipkg.Service) error {
	var m platform.Machine
	if svc.Detect != nil {
		m = svc.Detect(ctx)
	} else {
		m = platform.DetectSystem(ctx, shell.CleanEnviron(svc.Environ))
	}
	switch {
	case m.OS == "windows" && m.Privilege.Elevated:
		return refusef("%s", approveElevated)
	case m.OS != "windows" && (m.Privilege.Root || m.Privilege.SudoUser != ""):
		return refusef("%s", approveRootUnix)
	}
	return nil
}

// approvable checks a record before the question (step 4) and after it (step
// 10): it waits for approval, is not expired, belongs to the binding this
// machine has now, which holds the packages allowance, and the parent
// acknowledged its plan. It returns the parent's label (escaped) and nil, or
// a refusal (exit 2) that says why.
func approvable(dir string, r pkgrequest.Record, now time.Time) (string, error) {
	switch {
	case r.State == pkgrequest.StatePlanning:
		return "", refusef("the agent is still making the plan of this request; try again in a moment. Nothing was run")
	case r.State == pkgrequest.StateRunning:
		return "", refusef("this request is being installed already; nothing was run")
	case r.State != pkgrequest.StateAwaitingApproval:
		return "", refusef("this request has ended (%s: %s); nothing was run", r.State, pkgrequest.Message(r.State, r.Reason))
	case !now.Before(r.ExpiresAt):
		return "", refusef("this request has expired (%s); nothing was run", pkgrequest.Message(pkgrequest.StateExpired, ""))
	case r.Plan == nil:
		return "", refusef("this request has no plan; nothing was run")
	}
	b, err := remote.LoadBinding(dir)
	switch {
	case errors.Is(err, remote.ErrNotBound):
		return "", refusef("this machine is no longer bound to the parent that sent the request (%s); nothing was run", pkgrequest.ErrorText(pkgrequest.ReasonBindingChanged))
	case err != nil:
		return "", refusef("this machine's parent binding cannot be read, so the request cannot be checked; nothing was run")
	case pkgrequest.BindingIDOf(b.Credential) != r.BindingID:
		return "", refusef("the request came through another parent binding (%s); nothing was run", pkgrequest.ErrorText(pkgrequest.ReasonBindingChanged))
	}
	ok, err := remote.AllowedNow(dir, b.Credential, remote.CapPackages)
	switch {
	case err != nil:
		return "", refusef("%s; nothing was run", printable(err.Error()))
	case !ok:
		return "", refusef("package requests are no longer allowed on this machine (`envmgr agent allow packages` gives them back); nothing was run")
	case !acknowledged(r):
		return "", refusef("the parent has not received this plan yet, so it cannot be approved: the agent (`envmgr agent run`) sends it while it is connected. Try again once the parent shows the plan; nothing was run")
	}
	return `"` + printable(b.Parent) + `"`, nil
}

// planChanged is step 6 with another plan id: the request becomes
// plan_changed (when it still waits), the local preview is shown with the
// command that installs it anyway, nothing runs, exit 1.
func (c *pendingCmd) planChanged(st *pkgrequest.Store, p *install.Prepared, r pkgrequest.Record, stderr io.Writer) error {
	err := st.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		if i := indexOf(recs, r.ID); i >= 0 && recs[i].State == pkgrequest.StateAwaitingApproval {
			closeAs(&recs[i], pkgrequest.StatePlanChanged, "", now)
		}
		return recs, nil
	})
	fmt.Fprintln(stderr, "The plan on this machine now:")
	_ = p.WritePreview(stderr)
	if err != nil {
		warn(stderr, "the request could not be marked as changed ("+err.Error()+")")
	}
	return exitcode.New(exitcode.Failed, fmt.Errorf("the plan changed since the parent's request; nothing was run. To install it yourself: `%s`", installHint(r.Spec)))
}

// rejected is "n" at the question: the request becomes rejected.
func (c *pendingCmd) rejected(st *pkgrequest.Store, id string, stderr io.Writer) error {
	err := st.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		if i := indexOf(recs, id); i >= 0 && rejectable(recs[i].State, recs[i].Reason) == nil {
			closeAs(&recs[i], pkgrequest.StateRejected, "", now)
		}
		return recs, nil
	})
	if err != nil {
		return failed(err)
	}
	fmt.Fprintln(stderr, "Rejected; nothing was installed. The parent sees it when the agent reports.")
	return nil
}

// finalState is the state and reason of a run with exit code code (step 12),
// and the exit code the result records.
func finalState(code int) (state, reason string, resultCode int) {
	switch code {
	case exitcode.OK:
		return pkgrequest.StateFinished, "", exitcode.OK
	case exitcode.NeedsPerson:
		return pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson, exitcode.NeedsPerson
	case exitcode.Interrupted:
		return pkgrequest.StateFailed, pkgrequest.ReasonInterrupted, exitcode.Interrupted
	}
	return pkgrequest.StateFailed, pkgrequest.ReasonInstallFailed, exitcode.Failed
}

// runResult is the summary of a run that leaves the machine (section 8):
// names, outcomes, managers and the elevation flag; never a reason, a
// command line or a retry command.
func runResult(rep install.Report, code int) *pkgrequest.RunResult {
	res := &pkgrequest.RunResult{ExitCode: code, Reboot: rep.Reboot, NewShell: len(rep.NewShell) > 0, Items: []pkgrequest.ResultItem{}}
	for _, it := range rep.Items {
		res.Items = append(res.Items, pkgrequest.ResultItem{Name: it.Name, Outcome: outcomeName(it.Outcome), Manager: string(it.Manager), Elevated: it.Elevated})
	}
	return res
}

func outcomeName(o install.Outcome) string {
	switch o {
	case install.Installed:
		return pkgrequest.OutcomeInstalled
	case install.Already:
		return pkgrequest.OutcomePresent
	case install.NeedsPerson:
		return pkgrequest.OutcomeNeedsPerson
	case install.Skipped:
		return pkgrequest.OutcomeSkipped
	case install.NotRun:
		return pkgrequest.OutcomeNotRun
	case install.Interrupted:
		return pkgrequest.OutcomeInterrupted
	}
	return pkgrequest.OutcomeFailed
}
