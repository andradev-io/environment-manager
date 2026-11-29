package steps

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Profiles lists the profiles and whether those sourced from a config server
// have an API key (plan section 5, "profiles"). In this stage it is status
// only: it creates nothing and stores no key.
type Profiles struct{ d *deps }

func (s *Profiles) ID() setup.ID      { return setup.IDProfiles }
func (s *Profiles) Title() string     { return "Profiles" }
func (s *Profiles) After() []setup.ID { return []setup.ID{setup.IDLink} }

func (s *Profiles) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	if env.Store == nil {
		return setup.Status{State: setup.StateUnknown, Summary: "no profile store"}, nil
	}
	names, err := env.Store.List()
	if err != nil {
		return setup.Status{State: setup.StateUnknown, Summary: "the profiles cannot be listed: " + err.Error()}, nil
	}
	st := setup.Status{}
	readable, broken, noKey, unknownKey := 0, 0, 0, 0
	first := ""
	for _, name := range names {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		p, err := env.Store.Get(name)
		if errors.Is(err, profile.ErrNotFound) {
			continue
		}
		if err != nil {
			broken++
			st.Findings = append(st.Findings, setup.Finding{State: setup.StatePartial, Item: name, Detail: "does not load: " + err.Error(),
				Fix: "correct " + filepath.Join(env.Store.Dir, "profiles", name+".json") + " by hand, then: envmgr profile show " + name})
			continue
		}
		readable++
		if first == "" {
			first = name
		}
		f := setup.Finding{State: setup.StateDone, Item: name}
		parts := []string{plural(len(p.Vars), "variable", "variables")}
		if n := len(p.Secrets); n > 0 {
			parts = append(parts, plural(n, "secret reference", "secret references"))
		}
		if len(p.Hosts) > 0 {
			parts = append(parts, plural(len(p.Hosts), "hosts entry", "hosts entries"))
		}
		if src := p.Source; src != nil {
			parts = append(parts, "from "+redact(src.Server)+" "+src.App+"/"+src.Env)
			kctx, cancel := context.WithTimeout(ctx, keyTimeout)
			_, from, kerr := s.d.findKey(kctx, src.Server, src.App, src.Env)
			cancel()
			switch {
			case kerr == nil:
				parts = append(parts, "API key found ("+from+")")
			case errors.Is(kerr, configsrc.ErrNoKey):
				noKey++
				f.State = setup.StatePartial
				parts = append(parts, "no API key")
				f.Fix = "envmgr config login " + src.App + "/" + src.Env + " --server " + redact(src.Server)
			default:
				unknownKey++
				f.State = setup.StateUnknown
				parts = append(parts, "API key: unknown ("+kerr.Error()+")")
			}
		}
		if p.RemoteWritten {
			parts = append(parts, "written by a parent machine: review it with envmgr profile show "+name)
		}
		f.Detail = strings.Join(parts, ", ")
		st.Findings = append(st.Findings, f)
	}
	switch {
	case broken > 0 || noKey > 0:
		st.State = setup.StatePartial
		var p []string
		if broken > 0 {
			p = append(p, plural(broken, "profile does", "profiles do")+" not load")
		}
		if noKey > 0 {
			p = append(p, plural(noKey, "profile has", "profiles have")+" no API key")
		}
		st.Summary = strings.Join(p, "; ")
	case unknownKey > 0:
		st.State, st.Summary = setup.StateUnknown, "could not tell whether "+plural(unknownKey, "profile has", "profiles have")+" an API key"
	case readable == 0:
		st.State, st.Summary = setup.StateTodo, "no profiles"
	default:
		st.State, st.Summary = setup.StateDone, plural(readable, "profile", "profiles")
	}
	if first != "" {
		k := shell.Bash
		if env.Machine.OS == "windows" {
			k = shell.PowerShell
		}
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateDone, Item: "activate",
			Detail: "setup cannot change this shell; to use a profile here: " + shell.EvalCommand(k, "envmgr use "+first)})
	}
	return st, ctx.Err()
}

// Prepare: status only. No profiles is skipped with the command that creates
// one; profiles that need a person are listed with their fixes.
func (s *Profiles) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	if st.State == setup.StateTodo {
		return nil, skipf("this version only lists profiles; create one with: envmgr set <profile> <VAR> <value>")
	}
	return nil, nil
}
