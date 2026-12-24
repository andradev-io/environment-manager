package steps

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// Link links (or copies) the entries of the registered repository's manifest
// into place through dotfiles.Service.Link, whose guard and lock protect
// every write (plan section 5, "link"). Under --yes it links only entries in
// state missing whose real destination is inside home and that are not a
// sensitive destination never approved (dotfiles.Item.Sensitive, Approved),
// and only with --link or --copy. What it links is recorded as approved.
type Link struct{ d *deps }

func (s *Link) ID() setup.ID      { return setup.IDLink }
func (s *Link) Title() string     { return "Link dotfiles" }
func (s *Link) After() []setup.ID { return []setup.ID{setup.IDDotfiles, setup.IDSecrets} }

// linkMode returns the mode --link/--copy asked for ("" = none).
func linkMode(env *setup.Env) (string, error) {
	v, ok := answer(env, AnswerLinkMode)
	if !ok {
		return "", nil
	}
	switch strings.ToLower(v) {
	case LinkModeSymlink, "link":
		return LinkModeSymlink, nil
	case LinkModeCopy:
		return LinkModeCopy, nil
	}
	return "", fmt.Errorf("%s: %q is not %q or %q", AnswerLinkMode, v, LinkModeSymlink, LinkModeCopy)
}

// actionable reports whether Link would write an entry.
func actionable(st dotfiles.State) bool {
	switch st {
	case dotfiles.StateMissing, dotfiles.StateConflict, dotfiles.StateWrongLink, dotfiles.StateInterrupted:
		return true
	}
	return false
}

type linkFacts struct {
	plan    dotfiles.Plan
	noRepo  bool  // nothing registered
	repoErr error // registered, but the repository or its manifest cannot be used
	cfgErr  error // dotfiles.json cannot be read
}

func (s *Link) facts(env *setup.Env) linkFacts {
	svc := s.d.service(env)
	var f linkFacts
	_, ok, err := svc.Store.LoadConfig()
	switch {
	case err != nil:
		f.cfgErr = err
		return f
	case !ok:
		f.noRepo = true
		return f
	}
	f.plan, f.repoErr = svc.Plan("")
	return f
}

func (s *Link) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	mode, err := linkMode(env)
	if err != nil {
		return setup.Status{}, err
	}
	requested := mode != ""
	f := s.facts(env)
	_, dotfilesRequested := answer(env, AnswerDotfilesSource)
	switch {
	case f.cfgErr != nil:
		return setup.Status{State: setup.StateUnknown, Summary: "dotfiles.json cannot be read (see the dotfiles step)"}, nil
	case f.noRepo && requested && !dotfilesRequested:
		return setup.Status{State: setup.StateBlocked, Summary: "--link was given, but no dotfiles repository is registered",
			Findings: []setup.Finding{{State: setup.StateBlocked, Item: "repository", Detail: "none registered", Fix: "pass --dotfiles <source|dir>, or run envmgr dotfiles clone <source>"}}}, nil
	case f.noRepo:
		return setup.Status{State: setup.StateNotApplicable, Summary: "no repository yet"}, nil
	case f.repoErr != nil && requested:
		return setup.Status{State: setup.StateBlocked, Summary: "the repository cannot be linked: " + f.repoErr.Error(),
			Findings: []setup.Finding{{State: setup.StateBlocked, Item: "manifest", Detail: f.repoErr.Error(), Fix: "fix " + dotfiles.ManifestFile + " in the repository, then: envmgr dotfiles status"}}}, nil
	case f.repoErr != nil:
		return setup.Status{State: setup.StateNotApplicable, Summary: "the repository cannot be used yet (see the dotfiles step): " + f.repoErr.Error()}, nil
	}
	return s.status(env, f.plan), ctx.Err()
}

func (s *Link) status(env *setup.Env, p dotfiles.Plan) setup.Status {
	st := setup.Status{State: setup.StateDone}
	todo, left, copied := 0, 0, 0
	for _, it := range p.Items {
		fd := setup.Finding{Item: homeShort(it.Dest, p.Home), Detail: itemDetail(it, p)}
		switch {
		case it.InPlace():
			fd.State = setup.StateDone
			if it.State == dotfiles.StateCopied {
				copied++
			}
		case actionable(it.State):
			fd.State = setup.StatePartial
			todo++
		default:
			fd.State = setup.StateBlocked
			fd.Fix = itemFix(it)
			left++
		}
		st.Findings = append(st.Findings, fd)
	}
	switch {
	case todo == 0 && left == 0:
		st.Summary = plural(len(p.Items), "entry", "entries") + " in place"
	case todo > 0:
		st.State = setup.StatePartial
		st.Summary = plural(todo, "entry", "entries") + " to link"
	default:
		st.State = setup.StatePartial
		st.Summary = plural(left, "entry needs", "entries need") + " a fix in the repository"
	}
	if copied > 0 {
		st.Summary += "; copies are not updated by this check"
	}
	return st
}

// itemDetail is the state, source and real path of an entry (escaped by the
// runner).
func itemDetail(it dotfiles.Item, p dotfiles.Plan) string {
	d := string(it.State) + " <- " + it.Link.Src
	if it.Real != "" && !samePath(it.Real, it.Dest) {
		d += " (real path: " + it.Real + ")"
	}
	if it.Detail != "" {
		d += " (" + it.Detail + ")"
	}
	return d
}

func itemFix(it dotfiles.Item) string {
	switch it.State {
	case dotfiles.StateSrcGone:
		return "add " + it.Link.Src + " to the repository or remove the entry from " + dotfiles.ManifestFile
	case dotfiles.StateRefused:
		return "envmgr will not write there: change the entry in " + dotfiles.ManifestFile
	}
	return "envmgr dotfiles status"
}

func (s *Link) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	if st.State == setup.StateDone {
		return nil, nil
	}
	mode, err := linkMode(env)
	if err != nil {
		return nil, err
	}
	if env.Unattended && mode == "" {
		return nil, skipf("linking was not requested (--link or --copy)")
	}
	f := s.facts(env)
	if f.cfgErr != nil || f.noRepo || f.repoErr != nil {
		return nil, nil
	}
	p := f.plan
	var acts []dotfiles.Item
	// Entries that need a fix in the repository are listed for a person in
	// every run, so that the run that links the others ends as the next run
	// does (needs a person), not as done.
	var blocked []setup.Leftover
	for _, it := range p.Items {
		switch {
		case actionable(it.State):
			acts = append(acts, it)
		case !it.InPlace():
			blocked = append(blocked, setup.Leftover{Text: homeShort(it.Dest, p.Home) + ": " + itemDetail(it, p), Command: itemFix(it)})
		}
	}
	if len(acts) == 0 {
		return nil, nil // only entries that need a fix in the repository (the runner lists them)
	}

	copyMode := mode == LinkModeCopy
	if !copyMode {
		ok, err := s.d.sys.symlinks()
		for tries := 0; !ok; tries++ {
			// --plan asks nothing either: the menu below shares its ID with the
			// --link flag, whose value is not one of the menu's choices.
			if env.Unattended || env.PlanOnly {
				return nil, &setup.PersonNeeded{Reason: "symbolic links are not allowed here (Developer Mode is off)",
					Leftovers: []setup.Leftover{{Text: "pass --copy to copy the files instead, or turn on Developer Mode", Command: "envmgr dotfiles link --copy"}}}
			}
			why := "Symbolic links are not allowed here (Developer Mode is off)."
			if err != nil {
				why = "Symbolic links could not be tested (" + err.Error() + ")."
			}
			k, aerr := ask.Choose(ctx, setup.Question{ID: AnswerLinkMode, Text: why}, []setup.Choice{
				{Key: "1", Label: "copy instead"},
				{Key: "2", Label: "I will turn on Developer Mode (check again)"},
				{Key: "s", Label: "skip"},
			})
			if aerr != nil {
				return nil, aerr
			}
			switch k {
			case "1":
				copyMode, ok = true, true
			case "2":
				if tries >= 2 {
					return nil, skipf("symbolic links are still not allowed")
				}
				ok, err = s.d.sys.symlinks()
			default:
				return nil, setup.ErrSkip
			}
		}
	}

	sel := map[string]linkSeen{}
	leftovers := blocked
	for _, it := range acts {
		if env.Unattended && (it.State != dotfiles.StateMissing || !p.Guard.InsideHome(it)) {
			why := string(it.State)
			if it.State == dotfiles.StateMissing {
				why = "outside your home (real path " + it.Real + ")"
			}
			leftovers = append(leftovers, setup.Leftover{Text: homeShort(it.Dest, p.Home) + ": " + why + "; --yes links only missing entries inside your home", Command: "envmgr dotfiles link"})
			continue
		}
		if env.Unattended && it.Sensitive && !it.Approved {
			// a destination that can run code or hold credentials, never
			// approved: --yes does not link it (see dotfiles.Item.Sensitive)
			leftovers = append(leftovers, setup.Leftover{Text: homeShort(it.Dest, p.Home) + ": a sensitive destination (it can run code or hold credentials) not approved yet; --yes does not link it", Command: "envmgr dotfiles link"})
			continue
		}
		sel[destKey(it.Dest)] = linkSeen{item: it, srcReal: resolvedSrc(p.Guard, it.Src), intent: intentMode(p.Applied, it.Dest)}
	}
	if len(sel) == 0 {
		return nil, &setup.PersonNeeded{Reason: "nothing may be linked without a person", Leftovers: leftovers}
	}

	// The dry run names the backups; it takes no lock and writes nothing.
	svc := s.d.service(env)
	dry, err := svc.Link(ctx, dotfiles.LinkOptions{Dir: p.Repo, DryRun: true, Copy: copyMode, Only: func(it dotfiles.Item) bool {
		_, ok := sel[destKey(it.Dest)]
		return ok
	}})
	if err != nil {
		return nil, err
	}
	var backups []string
	for _, a := range dry.Actions {
		if a.Backup != "" {
			backups = append(backups, homeShort(a.Item.Dest, p.Home)+" -> "+homeShort(a.Backup, p.Home))
			if pv, ok := sel[destKey(a.Item.Dest)]; ok {
				pv.backup = true
				sel[destKey(a.Item.Dest)] = pv
			}
		}
	}
	return &linkOp{s: s, env: env, repo: p.Repo, home: p.Home, guard: p.Guard, copy: copyMode, sel: sel, backups: backups,
		leftovers: leftovers, fromFlag: mode != ""}, nil
}

// destKey is how a destination is compared (the OS's case rules).
func destKey(p string) string {
	p = filepath.Clean(p)
	if filepath.Separator == '\\' {
		return strings.ToLower(p)
	}
	return p
}

// linkSeen is one previewed entry: what Run must find again, under the
// dotfiles lock, before it writes that entry.
type linkSeen struct {
	item    dotfiles.Item
	srcReal string // the source with every link resolved ("" = could not be resolved)
	intent  string // the mode of an interrupted link's record ("" = none)
	backup  bool   // the preview moves what is at the destination aside
}

// resolvedSrc is p with every link and junction resolved (Guard.Real:
// filepath.EvalSymlinks does not follow junctions on Windows, so a junction
// retargeted after the preview went unseen), "" when that fails.
func resolvedSrc(g dotfiles.Guard, p string) string {
	r, err := g.Real(p)
	if err != nil {
		return ""
	}
	return r
}

// intentMode is the mode of the unfinished link recorded for dest ("" none).
func intentMode(a dotfiles.Applied, dest string) string {
	for _, l := range a.Links {
		if samePath(l.Dest, dest) && l.Intent != nil {
			return l.Intent.Mode
		}
	}
	return ""
}

// movesAside reports whether Link moves what is at its destination aside.
// For an entry in state conflict or wrong-link it does. For an interrupted
// entry it depends on what settling its record leaves at the destination,
// so a dry run of that one entry answers it, as the preview's dry run did: a
// dry run writes nothing and leaves applied as it is.
func movesAside(g dotfiles.Guard, it dotfiles.Item, applied dotfiles.Applied, copyMode bool) bool {
	if it.State != dotfiles.StateInterrupted {
		return it.State == dotfiles.StateConflict || it.State == dotfiles.StateWrongLink
	}
	acts := dotfiles.Apply([]dotfiles.Item{it}, &applied, dotfiles.Options{DryRun: true, Copy: copyMode, Guard: g})
	return len(acts) == 1 && acts[0].Backup != ""
}

// differs says how it (as Link planned it, under the lock) is not the
// previewed entry: "" when it is the same. Source (as named and resolved),
// state, real destination, detail, an interrupted record's mode and whether
// something is moved aside must all be as previewed.
func (pv linkSeen) differs(g dotfiles.Guard, it dotfiles.Item, applied dotfiles.Applied, copyMode bool) string {
	was := pv.item
	switch {
	case it.State != was.State:
		return fmt.Sprintf("was %s, now %s", was.State, it.State)
	case !samePath(it.Src, was.Src):
		return fmt.Sprintf("its source was %s, now %s", was.Src, it.Src)
	case pv.srcReal == "" || !samePath(resolvedSrc(g, it.Src), pv.srcReal):
		return fmt.Sprintf("its source %s now leads to %s, not %s", it.Src, resolvedSrc(g, it.Src), pv.srcReal)
	case !samePath(it.Real, was.Real):
		return fmt.Sprintf("it now leads to %s, not %s", it.Real, was.Real)
	case it.Detail != was.Detail:
		return fmt.Sprintf("was %q, now %q", was.Detail, it.Detail)
	case intentMode(applied, it.Dest) != pv.intent:
		return "the record of its interrupted link changed"
	case movesAside(g, it, applied, copyMode) != pv.backup:
		return "what would be moved aside changed"
	}
	return ""
}

type linkOp struct {
	s         *Link
	env       *setup.Env
	repo      string
	home      string
	guard     dotfiles.Guard // of the preview: how sources are resolved again
	copy      bool
	sel       map[string]linkSeen // previewed entries by destKey
	backups   []string
	leftovers []setup.Leftover // entries left to a person (--yes, or a fix in the repository)
	fromFlag  bool
}

func (o *linkOp) command() []string {
	argv := append([]string{"envmgr", "dotfiles"}, o.s.d.homeArgs(o.env)...)
	argv = append(argv, "link")
	if o.copy {
		argv = append(argv, "--copy")
	}
	return argv
}

func (o *linkOp) Preview() []setup.Action {
	verb := "link"
	if o.copy {
		verb = "copy"
	}
	var names []string
	for _, pv := range o.sel {
		names = append(names, homeShort(pv.item.Dest, o.home))
	}
	sort.Strings(names)
	summary := fmt.Sprintf("%s %s from %s: %s", verb, plural(len(o.sel), "entry", "entries"), o.repo, strings.Join(names, ", "))
	if len(o.leftovers) > 0 {
		summary += fmt.Sprintf(" (only these; %s left for a person)", plural(len(o.leftovers), "entry is", "entries are"))
	}
	return []setup.Action{{Summary: summary, Command: o.command(), Backups: o.backups, Elevated: elevated(o.env)}}
}

func (o *linkOp) Confirmation() setup.Question {
	text := "Link them?"
	if o.copy {
		text = "Copy them?"
	}
	if n := len(o.backups); n > 0 {
		text = plural(n, "existing file or folder", "existing files or folders") + " will be moved to a backup (listed above). " + text
	}
	return setup.Question{ID: qLinkConfirm, Text: text, Unattended: o.fromFlag && len(o.backups) == 0}
}

func (o *linkOp) Run(ctx context.Context, term setup.IO) setup.Result {
	if err := ctx.Err(); err != nil {
		return setup.Result{Outcome: setup.Interrupted, Err: err}
	}
	svc := o.s.d.service(o.env)
	seen := map[string]bool{}
	var changed []string // previewed entries that are no longer as previewed
	// Only runs under the dotfiles lock, after Link planned the previewed
	// repository and before it writes anything, so nothing can change between
	// this check and the writes (other than by a process that ignores the
	// lock). Its first call checks that the previewed repository is still the
	// registered one; when it is not, every entry is left alone.
	first := true
	var repoChanged error
	var applied dotfiles.Applied
	// Approve: what is linked here was previewed and confirmed (or, under
	// --yes, is not sensitive or was approved before), so `dotfiles pull`
	// does not ask about it again.
	res, err := svc.Link(ctx, dotfiles.LinkOptions{Dir: o.repo, Copy: o.copy, Approve: true, Only: func(it dotfiles.Item) bool {
		if first {
			first = false
			repoChanged = o.registeredStill(svc)
			var aerr error
			if applied, aerr = svc.Store.LoadApplied(); aerr != nil && repoChanged == nil {
				repoChanged = fmt.Errorf("the link record cannot be read: %w", aerr)
			}
		}
		if repoChanged != nil {
			return false
		}
		k := destKey(it.Dest)
		pv, ok := o.sel[k]
		if !ok {
			return false
		}
		seen[k] = true
		if why := pv.differs(o.guard, it, applied, o.copy); why != "" {
			changed = append(changed, homeShort(it.Dest, o.home)+": "+why)
			return false
		}
		return true
	}})
	if repoChanged == nil && err == nil {
		for k, pv := range o.sel {
			if !seen[k] {
				changed = append(changed, homeShort(pv.item.Dest, o.home)+": no longer in the manifest")
			}
		}
	}
	failed := dotfiles.WriteActions(term.Err, res.Actions)
	for _, c := range changed {
		fmt.Fprintf(term.Err, "%-22s %s\n", "changed, left alone", dotfiles.Printable(c))
	}
	out := setup.Result{Leftovers: o.leftovers}
	for _, a := range res.Actions {
		if a.Err == nil && (a.Op == "linked" || a.Op == "copied" || a.Op == "completed") {
			out.Changed = append(out.Changed, a.Item.Dest)
		}
	}
	switch {
	case err != nil && ctx.Err() != nil:
		out.Outcome, out.Err = setup.Interrupted, err
	case err != nil:
		out.Outcome, out.Err = setup.Failed, err
	case repoChanged != nil:
		out.Outcome, out.Err = setup.Failed, fmt.Errorf("%w after the preview (it showed %s); nothing was linked", repoChanged, o.repo)
	case failed > 0 || len(changed) > 0:
		out.Outcome = setup.Failed
		var parts []string
		if failed > 0 {
			parts = append(parts, fmt.Sprintf("%d of %d entries failed", failed, len(res.Actions)))
		}
		if len(changed) > 0 {
			parts = append(parts, plural(len(changed), "entry", "entries")+" changed after the preview and were left alone")
		}
		out.Err = errors.New(strings.Join(parts, "; "))
	case len(o.leftovers) > 0:
		out.Outcome = setup.NeedsPerson
	default:
		out.Outcome = setup.Done
	}
	return out
}

// registeredStill reports (as an error) that the previewed repository is no
// longer the registered one.
func (o *linkOp) registeredStill(svc dotfiles.Service) error {
	cfg, ok, err := svc.Store.LoadConfig()
	switch {
	case err != nil:
		return fmt.Errorf("dotfiles.json cannot be read (%v)", err)
	case !ok:
		return errors.New("no dotfiles repository is registered any more")
	case !samePath(cfg.Dir, o.repo):
		return fmt.Errorf("another dotfiles repository is registered now (%s)", cfg.Dir)
	}
	return nil
}
