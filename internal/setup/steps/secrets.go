package steps

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// Secrets reports whether gopass is usable and whether the profiles' secret
// references are found (plan section 5, "secrets"). In this stage it is
// status only: it shows what secretcheck.Check found and the command to run,
// asks nothing and writes nothing. Nothing is decrypted.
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

// Prepare: status only. A to-do that only offers something (a store, an
// install) is skipped; whatever needs a person is reported with its fix.
func (s *Secrets) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	switch st.State {
	case setup.StateDone:
		return nil, nil
	case setup.StateTodo:
		rep, err := secretcheck.Check(ctx, env.Secrets, env.Store, secretcheck.CheckOptions{})
		if err != nil {
			return nil, err
		}
		if len(rep.Problems) > 0 {
			return nil, nil
		}
		if s.Install != nil && rep.Status.State == secretcheck.NotInstalled && !env.Unattended && !env.PlanOnly {
			op, err := s.Install.Prepare(ctx, env, ask)
			if err != nil || op != nil {
				return op, err
			}
		}
		if len(rep.References) == 0 {
			return nil, skipf("this version only reports secrets; to set up a gopass store: envmgr secrets setup")
		}
		return nil, &setup.PersonNeeded{Reason: st.Summary, Leftovers: []setup.Leftover{{Text: "set up or clone the gopass store your profiles use", Command: "envmgr secrets setup"}}}
	}
	return nil, nil // needs a person; the findings carry the fixes
}
