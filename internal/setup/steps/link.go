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
// state missing whose real destination is inside home, and only with
// --link or --copy.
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
	for _, it := range p.Items {
		if actionable(it.State) {
			acts = append(acts, it)
		}
	}
	if len(acts) == 0 {
		return nil, nil // only entries that need a fix in the repository
	}

	copyMode := mode == LinkModeCopy
	if !copyMode {
		ok, err := s.d.sys.symlinks()
		for tries := 0; !ok; tries++ {
			if env.Unattended {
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

	sel := map[string]dotfiles.Item{}
	var leftovers []setup.Leftover
	for _, it := range acts {
		if env.Unattended && (it.State != dotfiles.StateMissing || !p.Guard.InsideHome(it)) {
			why := string(it.State)
			if it.State == dotfiles.StateMissing {
				why = "outside your home (real path " + it.Real + ")"
			}
			leftovers = append(leftovers, setup.Leftover{Text: homeShort(it.Dest, p.Home) + ": " + why + "; --yes links only missing entries inside your home", Command: "envmgr dotfiles link"})
			continue
		}
		sel[destKey(it.Dest)] = it
	}
	if len(sel) == 0 {
		return nil, &setup.PersonNeeded{Reason: "nothing may be linked without a person", Leftovers: leftovers}
	}

	// The dry run names the backups; it takes no lock and writes nothing.
	svc := s.d.service(env)
	dry, err := svc.Link(ctx, dotfiles.LinkOptions{DryRun: true, Copy: copyMode, Only: func(it dotfiles.Item) bool {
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
		}
	}
	return &linkOp{s: s, env: env, repo: p.Repo, home: p.Home, copy: copyMode, sel: sel, backups: backups,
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

type linkOp struct {
	s         *Link
	env       *setup.Env
	repo      string
	home      string
	copy      bool
	sel       map[string]dotfiles.Item // previewed entries by destKey
	backups   []string
	leftovers []setup.Leftover // entries --yes leaves to a person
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
	for _, it := range o.sel {
		names = append(names, homeShort(it.Dest, o.home))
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
	seen := map[string]bool{}
	var changed []string // previewed entries that are no longer as previewed
	res, err := o.s.d.service(o.env).Link(ctx, dotfiles.LinkOptions{Copy: o.copy, Only: func(it dotfiles.Item) bool {
		k := destKey(it.Dest)
		pv, ok := o.sel[k]
		if !ok {
			return false
		}
		seen[k] = true
		if it.State != pv.State || !samePath(it.Real, pv.Real) {
			changed = append(changed, fmt.Sprintf("%s: was %s, now %s", homeShort(it.Dest, o.home), pv.State, it.State))
			return false
		}
		return true
	}})
	for k, it := range o.sel {
		if !seen[k] && err == nil {
			changed = append(changed, homeShort(it.Dest, o.home)+": no longer in the manifest")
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
