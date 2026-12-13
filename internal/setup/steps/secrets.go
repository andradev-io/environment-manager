package steps

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Secrets reports whether gopass is usable and whether the profiles' secret
// references are found (plan section 5, "secrets"). Detect decrypts nothing
// and prompts for nothing. An attended run offers gopass's own store setup
// when there is no store (envmgr never creates a store or touches keys
// itself) and, when every reference is listed, an opt-in read test.
type Secrets struct {
	// Install offers to install gopass (phase 5); nil in phase 3.
	Install GopassInstaller
	d       *deps
}

func (s *Secrets) ID() setup.ID      { return setup.IDSecrets }
func (s *Secrets) Title() string     { return "Secrets" }
func (s *Secrets) After() []setup.ID { return []setup.ID{setup.IDDotfiles, setup.IDPackages} }

// Programs: the check runs gopass (found on PATH).
func (s *Secrets) Programs() []string { return []string{"gopass"} }

// gopassJustInstalled: an earlier step of this run installed gopass and it is
// not on this process's PATH yet.
func gopassJustInstalled(env *setup.Env) bool {
	for _, r := range env.Restarts {
		if slices.Contains(r.Tools, "gopass") {
			return true
		}
	}
	return false
}

func (s *Secrets) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	if env.Store == nil {
		return setup.Status{State: setup.StateUnknown, Summary: "no profile store"}, nil
	}
	if env.ProgramsNotAllowed {
		refs, problems, err := secretcheck.References(env.Store)
		if err != nil {
			return setup.Status{State: setup.StateUnknown, Summary: err.Error()}, nil
		}
		st := setup.Status{State: setup.StateUnknown, Summary: "gopass: unknown: not checked as administrator"}
		if len(refs) == 0 {
			st.State, st.Summary = setup.StateNotApplicable, "no profile has secret references (gopass not checked as administrator)"
		}
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateUnknown, Item: "gopass", Detail: "not checked as administrator", Fix: "run envmgr secrets status in a normal terminal"})
		s.problemFindings(env, &st, problems)
		return st, nil
	}
	if env.PlanOnly && gopassUnconfigured(env) {
		return s.unconfiguredStatus(env)
	}
	rep, err := secretcheck.Check(ctx, env.Secrets, env.Store, secretcheck.CheckOptions{})
	if err != nil {
		if ctx.Err() != nil {
			return setup.Status{}, ctx.Err()
		}
		return setup.Status{State: setup.StateUnknown, Summary: "the secret check failed: " + err.Error()}, nil
	}
	return s.status(env, rep), nil
}

// status applies the table of plan section 5 ("secrets"); the first matching
// row wins, and profiles that do not load are always listed.
func (s *Secrets) status(env *setup.Env, rep secretcheck.Report) setup.Status {
	gs := rep.Status
	hint := secretcheck.Hint(gs)
	refs := len(rep.References) > 0
	problems := len(rep.Problems) > 0
	missing, unknown := 0, 0
	for _, r := range rep.References {
		switch r.Listing {
		case secretcheck.Missing:
			missing++
		case secretcheck.ListUnknown:
			unknown++
		}
	}
	st := setup.Status{}
	gf := setup.Finding{Item: "gopass", Detail: gopassDetail(gs)}
	switch {
	case gs.State == secretcheck.NotInstalled && gopassJustInstalled(env):
		gf.Fix = "open a new terminal and run envmgr setup again"
		if refs {
			st.State, st.Summary = setup.StateBlocked, "gopass was installed but this terminal does not see it yet: open a new terminal"
		} else {
			st.State, st.Summary = setup.StateNotApplicable, "no profile has secret references (gopass was installed: open a new terminal to use it)"
		}
	case gs.State == secretcheck.NotInstalled && s.Install != nil:
		st.State, st.Summary = setup.StateTodo, "gopass is not installed"
		gf.Fix = hint
	case !refs && !problems && gs.State == secretcheck.NoStore:
		st.State, st.Summary = setup.StateTodo, "no profile has secret references; gopass has no store yet"
		gf.Fix = "to set one up: envmgr secrets setup (or gopass setup / gopass clone <url>)"
	case !refs && !problems:
		st.State, st.Summary = setup.StateNotApplicable, "no profile has secret references"
		if gs.State != secretcheck.Ready {
			gf.Detail += "; " + hint
		}
	case gs.State == secretcheck.Ready && missing == 0 && unknown == 0 && !problems:
		st.State, st.Summary = setup.StateDone, plural(len(rep.References), "secret reference", "secret references")+" found in the store"
	case refs && (gs.State == secretcheck.NotInstalled || gs.State == secretcheck.UnknownVersion || gs.State == secretcheck.TooOld):
		st.State, st.Summary = setup.StateBlocked, "profiles use secret references, but gopass cannot be used: "+gs.State.String()
		gf.Fix = hint
	case refs && gs.State == secretcheck.NoStore:
		st.State, st.Summary = setup.StateTodo, "profiles use secret references, but gopass has no store"
		gf.Fix = "set one up or clone yours: envmgr secrets setup (envmgr never handles your keys: bring the private key yourself)"
	case missing > 0:
		st.State, st.Summary = setup.StatePartial, plural(missing, "secret reference is", "secret references are")+" not found in the store"
	case problems:
		st.State, st.Summary = setup.StatePartial, plural(len(rep.Problems), "profile does", "profiles do")+" not load"
	default: // Failed, or references not listed
		st.State, st.Summary = setup.StateUnknown, "gopass could not be checked: "+gs.State.String()
		gf.Fix = hint
	}
	if gf.Fix == "" && gs.State != secretcheck.Ready && st.State != setup.StateNotApplicable && st.State != setup.StateDone {
		gf.Fix = hint
	}
	gf.State = st.State
	if gs.State == secretcheck.Ready {
		gf.State = setup.StateDone
	}
	st.Findings = append(st.Findings, gf)
	for _, r := range rep.References {
		if r.Listing != secretcheck.Missing {
			continue
		}
		st.Findings = append(st.Findings, setup.Finding{State: setup.StatePartial, Item: r.Profile + " " + r.Var,
			Detail: r.Ref.Describe() + " is not in the store",
			Fix:    "check the path with gopass ls, then: envmgr secrets ref " + r.Profile + " " + r.Var + " <path>"})
	}
	s.problemFindings(env, &st, rep.Problems)
	if refs && st.State != setup.StateDone {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateDone, Item: "commands", Detail: "envmgr secrets status; envmgr secrets check (add --decrypt to try reading them)"})
	}
	return st
}

// problemFindings lists the profiles that do not load; under --yes any of
// them makes the step need a person, whatever row matched.
func (s *Secrets) problemFindings(env *setup.Env, st *setup.Status, problems []secretcheck.Problem) {
	for _, p := range problems {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StatePartial, Item: "profile " + p.Profile, Detail: "does not load: " + errText(p.Err),
			Fix: "correct " + filepath.Join(env.Store.Dir, "profiles", p.Profile+".json") + " by hand, then: envmgr secrets check " + p.Profile})
	}
	if len(problems) > 0 && (st.State == setup.StateNotApplicable || st.State == setup.StateDone || st.State == setup.StateTodo) {
		st.State = setup.StatePartial
		st.Summary += "; " + plural(len(problems), "profile does", "profiles do") + " not load"
	}
}

func gopassDetail(gs secretcheck.StoreStatus) string {
	d := gs.State.String()
	if gs.Version != "" {
		d = "gopass " + gs.Version + ": " + d
	}
	if gs.Executable != "" {
		d += " (" + gs.Executable + ")"
	}
	if gs.State == secretcheck.Ready {
		d += ", " + plural(gs.Secrets, "secret", "secrets") + " in the store"
	}
	return d
}

// Prepare follows the table of Detect. In an attended run: a missing store is
// offered (gopass's own setup or clone, run by gopass on this terminal), and
// a done state offers to try reading the references (opt-in, values never
// shown). Under --yes and --plan nothing is asked and nothing is decrypted:
// an offer is skipped, or needs a person when profiles depend on it.
func (s *Secrets) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	attended := !env.Unattended && !env.PlanOnly
	switch st.State {
	case setup.StateDone:
		if !attended || env.ProgramsNotAllowed {
			return nil, nil
		}
		return s.prepareReadTest(ctx, env)
	case setup.StateTodo:
	default:
		return nil, nil // needs a person; the findings carry the fixes
	}
	rep, err := secretcheck.Check(ctx, env.Secrets, env.Store, secretcheck.CheckOptions{})
	if err != nil {
		return nil, err
	}
	if len(rep.Problems) > 0 {
		return nil, nil
	}
	refs := len(rep.References) > 0
	mode := "--yes"
	if env.PlanOnly {
		mode = "--plan"
	}
	switch rep.Status.State {
	case secretcheck.NotInstalled:
		if s.Install != nil && attended {
			op, err := s.Install.Prepare(ctx, env, ask)
			if err != nil || op != nil {
				return op, err
			}
		}
		if !refs {
			return nil, skipf("gopass is not installed, and no profile needs it yet")
		}
		return nil, &setup.PersonNeeded{Reason: st.Summary, Leftovers: []setup.Leftover{{Text: "install gopass: " + secretcheck.Hint(rep.Status), Command: "envmgr secrets status"}}}
	case secretcheck.NoStore:
		if attended {
			return s.prepareStore(ctx, env, ask)
		}
		if !refs {
			return nil, skipf("%s sets up no gopass store; to set one up, run envmgr setup in a terminal, or: envmgr secrets setup", mode)
		}
		return nil, &setup.PersonNeeded{Reason: st.Summary, Leftovers: []setup.Leftover{{Text: "set up or clone the gopass store your profiles use (in a terminal)", Command: "envmgr secrets setup"}}}
	}
	return nil, nil
}

// prepareStore asks how to set up the missing store: a new one (gopass
// setup), a clone of the person's own (gopass clone <url>), or skip. gopass
// does the work and asks its own questions; envmgr never handles keys.
func (s *Secrets) prepareStore(ctx context.Context, env *setup.Env, ask setup.Asker) (setup.Operation, error) {
	k, err := ask.Choose(ctx, setup.Question{ID: qSecretsStore,
		Text: "gopass has no store yet. envmgr can hand this terminal to gopass to set one up (envmgr never copies or uploads your private key: bring it yourself)."},
		[]setup.Choice{{Key: "1", Label: "a new store (gopass setup)"}, {Key: "2", Label: "clone your existing store (gopass clone)"}, {Key: "s", Label: "skip"}})
	if err != nil {
		return nil, err
	}
	op := &storeOp{d: s.d, env: env}
	switch k {
	case "s":
		return nil, skipf("you chose to skip the gopass store (later: envmgr secrets setup)")
	case "2":
		// Typed visibly (it is an address, not a key), but envmgr never
		// prints, logs or saves it: the preview shows <url>.
		url, err := ask.Input(ctx, setup.Question{ID: qSecretsClone, Text: "Address of your store's git repository (envmgr does not show or save it)"}, "", validCloneURL)
		if err != nil {
			return nil, err
		}
		op.url = url
	}
	cmd, err := s.d.setupCommand(ctx, op.url, secrets.Options{Env: shell.CleanEnviron(runEnviron(env))})
	if err != nil {
		return nil, scrubURL(err, op.url)
	}
	op.exe = cmd.Path
	return op, nil
}

// validCloneURL applies secrets.SetupCommand's own address rules (checked
// before it looks for gopass, so an empty environment starts nothing). Its
// messages never repeat the address.
func validCloneURL(v string) error {
	_, err := secrets.SetupCommand(context.Background(), v, secrets.Options{Env: []string{}})
	if errors.Is(err, secrets.ErrCloneURL) {
		return err
	}
	return nil
}

// scrubURL replaces the clone address in an error text (it may carry a
// token); errors from secrets never hold it, this is a second guard.
func scrubURL(err error, url string) error {
	if err == nil || url == "" || !strings.Contains(err.Error(), url) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), url, "<url>"))
}

// storeOp hands the terminal to `gopass setup` or `gopass clone <url>`, then
// checks the store again.
type storeOp struct {
	d   *deps
	env *setup.Env
	url string // never shown: the preview and Runs say <url>
	exe string // the gopass that will run
}

func (o *storeOp) verb() string {
	if o.url == "" {
		return "setup"
	}
	return "clone"
}

func (o *storeOp) Preview() []setup.Action {
	a := setup.Action{Elevated: elevated(o.env)}
	if o.url == "" {
		a.Summary = "Hand this terminal to gopass to create a new store; gopass asks its own questions (envmgr never copies or uploads your private key)"
		a.Command = []string{"envmgr", "secrets", "setup"}
		a.Runs = []string{o.exe, "setup"}
	} else {
		a.Summary = "Hand this terminal to gopass to clone your store; bring your private key yourself (envmgr never copies or uploads it)"
		a.Command = []string{"envmgr", "secrets", "setup", "--clone", "<url>"}
		a.Runs = []string{o.exe, "clone", "<url>"}
		a.Network = true
	}
	return []setup.Action{a}
}

func (o *storeOp) Confirmation() setup.Question {
	return setup.Question{ID: qSecretsConfirm, Text: "Start gopass " + o.verb() + " now? (envmgr waits until it ends)"}
}

// Run starts gopass attached to the terminal: stdin is envmgr's, stdout and
// stderr go to the stderr terminal (never envmgr's stdout). It is built with
// context.WithoutCancel, so a first Ctrl-C (which the terminal also delivers
// to gopass) does not kill a gopass the person is typing into; IO.Hold keeps
// a second one from ending envmgr while gopass runs.
func (o *storeOp) Run(ctx context.Context, term setup.IO) setup.Result {
	if ctx.Err() != nil {
		return setup.Result{Outcome: setup.Interrupted}
	}
	if term.Unattended || term.In == nil {
		return setup.Result{Outcome: setup.Failed, Err: errors.New("gopass " + o.verb() + " needs a person at a terminal: run envmgr secrets setup")}
	}
	cmd, err := o.d.setupCommand(context.WithoutCancel(ctx), o.url, secrets.Options{Env: shell.CleanEnviron(runEnviron(o.env))})
	if err != nil {
		return setup.Result{Outcome: setup.Failed, Err: scrubURL(err, o.url)}
	}
	cmd.Stdin = term.In
	cmd.Stdout = term.Err
	cmd.Stderr = term.Err
	fmt.Fprintf(term.Err, "  Starting gopass %s; envmgr waits until it ends.\n", o.verb())
	release := func() {}
	if term.Hold != nil {
		release = term.Hold("gopass " + o.verb() + " is running; envmgr waits for it to end")
	}
	runErr := o.d.runSetup(cmd)
	release()
	if runErr != nil {
		return setup.Result{Outcome: setup.Failed, Err: scrubURL(fmt.Errorf("gopass %s ended with an error (%v); see envmgr secrets status", o.verb(), runErr), o.url)}
	}
	// Check again: did gopass leave a usable store?
	rep, err := secretcheck.Check(ctx, o.env.Secrets, o.env.Store, secretcheck.CheckOptions{})
	if err != nil {
		if ctx.Err() != nil {
			return setup.Result{Outcome: setup.Interrupted, Err: errors.New("gopass ended; checking the store was interrupted (see envmgr secrets status)")}
		}
		return setup.Result{Outcome: setup.Failed, Err: fmt.Errorf("gopass ended; checking the store failed: %v", err)}
	}
	if rep.Status.State != secretcheck.Ready {
		return setup.Result{Outcome: setup.Failed, Err: fmt.Errorf("gopass ended, but the store is still %s: %s", rep.Status.State, secretcheck.Hint(rep.Status))}
	}
	fmt.Fprintf(term.Err, "  gopass store ready: %s\n", plural(rep.Status.Secrets, "secret", "secrets"))
	changed := "gopass store created (gopass setup)"
	if o.url != "" {
		changed = "gopass store cloned (gopass clone)"
	}
	return setup.Result{Outcome: setup.Done, Changed: []string{changed}}
}

// prepareReadTest offers to read each listed reference once (opt-in: the
// person confirms it after the preview). Nothing is read in Prepare.
func (s *Secrets) prepareReadTest(ctx context.Context, env *setup.Env) (setup.Operation, error) {
	rep, err := secretcheck.Check(ctx, env.Secrets, env.Store, secretcheck.CheckOptions{})
	if err != nil {
		return nil, err
	}
	if rep.Status.State != secretcheck.Ready {
		return nil, nil
	}
	op := &readTestOp{env: env, exe: rep.Status.Executable}
	if op.exe == "" {
		op.exe = "gopass"
	}
	seen := map[profile.SecretRef]bool{}
	for _, r := range rep.References {
		if r.Listing != secretcheck.Listed || seen[r.Ref] {
			continue
		}
		seen[r.Ref] = true
		op.refs = append(op.refs, r)
	}
	if len(op.refs) == 0 {
		return nil, nil
	}
	return op, nil
}

// readTestOp reads each distinct listed reference once through
// secretcheck.Check (Decrypt, interactive on the terminal) and throws the
// values away.
type readTestOp struct {
	env  *setup.Env
	exe  string
	refs []secretcheck.Reference // distinct, listed
}

// showArgs is the argv the provider runs for one read (secrets.Gopass).
func showArgs(ref profile.SecretRef) []string {
	args := []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false"}
	if ref.Field == "" {
		return append(args, "-o", "--", ref.Path)
	}
	return append(args, "--", ref.Path, ref.Field)
}

func (o *readTestOp) Preview() []setup.Action {
	el := elevated(o.env)
	acts := []setup.Action{
		{Summary: "Check gopass (gopass may ask for your passphrase during the reads below; no value is shown)", Command: []string{"envmgr", "secrets", "check", "--decrypt"}, Runs: []string{o.exe, "--version"}, Elevated: el},
		{Summary: "List the store (names only)", Runs: []string{o.exe, "ls", "--flat"}, Elevated: el},
	}
	for _, r := range o.refs {
		acts = append(acts, setup.Action{
			Summary:  fmt.Sprintf("Read %s of profile %s (%s) once; the value is thrown away", r.Var, r.Profile, r.Ref.Describe()),
			Runs:     append([]string{o.exe}, showArgs(r.Ref)...),
			Elevated: el,
		})
	}
	return acts
}

func (o *readTestOp) Confirmation() setup.Question {
	return setup.Question{ID: qSecretsRead, Text: "Try reading " + plural(len(o.refs), "secret reference", "secret references") + " now? (values are never shown)"}
}

func (o *readTestOp) Run(ctx context.Context, term setup.IO) setup.Result {
	if ctx.Err() != nil {
		return setup.Result{Outcome: setup.Interrupted}
	}
	opts := secretcheck.CheckOptions{Decrypt: true, Mode: secrets.Interactive, Stdin: term.In, Stderr: term.Err}
	if term.Unattended || term.In == nil {
		opts.Mode, opts.Stdin = secrets.NeverPrompt, nil
	}
	rep, err := secretcheck.Check(ctx, o.env.Secrets, o.env.Store, opts)
	if err != nil {
		if ctx.Err() != nil {
			return setup.Result{Outcome: setup.Interrupted, Err: errors.New("the read test was stopped before it finished")}
		}
		return setup.Result{Outcome: setup.Failed, Err: err}
	}
	var left []setup.Leftover
	for _, r := range rep.References {
		state := "readable"
		switch {
		case r.Listing == secretcheck.Missing:
			state = "MISSING: " + errText(r.Err)
		case r.Decrypt == secretcheck.Unreadable:
			state = "UNREADABLE: " + errText(r.Err)
		case r.Decrypt != secretcheck.Readable:
			state = "not tested"
		}
		fmt.Fprintf(term.Err, "  %s %s (%s): %s\n", printable(r.Profile), printable(r.Var), printable(r.Ref.Describe()), printable(state))
		if state != "readable" {
			left = append(left, setup.Leftover{Text: r.Profile + " " + r.Var + " (" + r.Ref.Describe() + ") could not be read", Command: "envmgr secrets check " + r.Profile + " --decrypt"})
		}
	}
	if len(left) > 0 {
		return setup.Result{Outcome: setup.NeedsPerson, Err: errors.New(plural(len(left), "secret reference", "secret references") + " could not be read"), Leftovers: left}
	}
	return setup.Result{Outcome: setup.AlreadyDone}
}
