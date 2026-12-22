package steps

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Profiles lists the profiles and whether those sourced from a config server
// have an API key and were fetched once (plan section 5, "profiles"). An
// attended run offers, until the person chooses "done": a profile with a
// variable, a profile from a config server (source, then the API key by
// hidden input, then one fetch; each part is detected on its own, so a
// re-run resumes at the missing one) and a gopass reference. Every write goes
// through internal/profileops. --yes and --plan ask nothing and write
// nothing. The wizard cannot activate a profile in the shell that started
// it: it prints the line to run.
type Profiles struct{ d *deps }

func (s *Profiles) ID() setup.ID      { return setup.IDProfiles }
func (s *Profiles) Title() string     { return "Profiles" }
func (s *Profiles) After() []setup.ID { return []setup.ID{setup.IDLink} }

// Programs: offering a gopass reference lists the store (`gopass ls --flat`,
// names only), so in an elevated process gopass is asked about first.
func (s *Profiles) Programs() []string { return []string{"gopass"} }

// keyState is what the lookup of a config-server profile's API key found.
type keyState int

const (
	keyFound keyState = iota
	keyMissing
	keyUnknown
)

// lookupKey looks the key up within keyTimeout (a locked key store must not
// hold the wizard). It never prompts and never decrypts anything.
func (d *deps) lookupKey(ctx context.Context, src profile.Source) (keyState, string, error) {
	kctx, cancel := context.WithTimeout(ctx, keyTimeout)
	defer cancel()
	_, from, err := d.findKey(kctx, src.Server, src.App, src.Env)
	switch {
	case err == nil:
		return keyFound, from, nil
	case errors.Is(err, configsrc.ErrNoKey):
		return keyMissing, "", nil
	default:
		return keyUnknown, "", err
	}
}

// fetched reports whether src was fetched on this machine (the offline cache
// holds a copy): the last part of a config-server profile. A file read only.
func fetched(env *setup.Env, src profile.Source) bool {
	_, _, ok := configsrc.Cache{Dir: env.Store.Dir}.Get(src.Server, src.App, src.Env)
	return ok
}

// parentKey is the key state of a source a parent set: the login record of
// exactly its account (configsrc.LoginRecorded), never d.findKey, which
// consults $ENVMGR_CONFIG_API_KEY and the server-wide key that such a source
// never uses. A file read only.
func parentKey(env *setup.Env, src profile.Source) keyState {
	if configsrc.LoginRecorded(env.Store.Dir, src.Server, src.App, src.Env) {
		return keyFound
	}
	return keyMissing
}

// loginCommand is the command that stores the API key of the source profile
// name holds, quoted for this machine's shell. It names the profile, never
// the server (decision G3-17), so it is used only where the profile already
// holds that source.
func loginCommand(name string) string {
	return setup.FormatCommand(runtime.GOOS, []string{"envmgr", "config", "login", "--profile", name})
}

// typedLoginCommand stores src's API key: the full form, for a source the
// person typed in this run that the profile does not hold yet (`--profile`
// would refuse it). Quoted for this machine's shell, the server URL
// credentials-redacted by FormatCommand.
func typedLoginCommand(src profile.Source) string {
	return setup.FormatCommand(runtime.GOOS, []string{"envmgr", "config", "login", src.App + "/" + src.Env, "--server", src.Server})
}

// parentSourceHint is printed when the person names a profile whose equal
// source a parent set: the wizard asks no key and fetches nothing for it,
// and offers no adoption (G3-17, G3-20).
func parentSourceHint(name string, src profile.Source) string {
	return fmt.Sprintf("the source of %s was set by your parent; it uses only a key stored for exactly %s/%s on its server; let it fetch with `envmgr config login --profile %s` and `envmgr config accept %s`",
		name, src.App, src.Env, name, name)
}

// activationLine is the line that activates name in this machine's usual
// shell: setup itself cannot change the shell that started it.
func activationLine(env *setup.Env, name string) string {
	k := shell.Bash
	if env.Machine.OS == "windows" {
		k = shell.PowerShell
	}
	return shell.EvalCommand(k, "envmgr use "+name)
}

func (s *Profiles) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	if env.Store == nil {
		return setup.Status{State: setup.StateUnknown, Summary: "no profile store"}, nil
	}
	names, err := env.Store.List()
	if err != nil {
		return setup.Status{State: setup.StateUnknown, Summary: "the profiles cannot be listed: " + err.Error()}, nil
	}
	st := setup.Status{}
	readable, broken, noKey, unknownKey, notFetched, notAccepted := 0, 0, 0, 0, 0, 0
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
		if src := p.Source; src != nil && p.SourceFromParent {
			parts = append(parts, "from "+redact(src.Server)+" "+src.App+"/"+src.Env)
			parts = append(parts, s.parentFinding(env, &f, name, *src, p.RemoteWritten, &noKey, &notAccepted))
		} else if src != nil {
			parts = append(parts, "from "+redact(src.Server)+" "+src.App+"/"+src.Env)
			state, from, kerr := s.d.lookupKey(ctx, *src)
			switch state {
			case keyFound:
				parts = append(parts, "API key found ("+from+")")
				if !fetched(env, *src) {
					notFetched++
					f.State = setup.StateTodo
					parts = append(parts, "not fetched on this machine yet")
					f.Fix = "envmgr setup --step profiles (fetches it once), or: envmgr use " + name
				}
			case keyMissing:
				noKey++
				f.State = setup.StatePartial
				parts = append(parts, "no API key")
				f.Fix = loginCommand(name)
			default:
				unknownKey++
				f.State = setup.StateUnknown
				parts = append(parts, "API key: unknown ("+kerr.Error()+")")
			}
		}
		if p.RemoteWritten && !p.SourceFromParent {
			parts = append(parts, "written by a parent machine: review it with envmgr profile show "+name)
		}
		f.Detail = strings.Join(parts, ", ")
		st.Findings = append(st.Findings, f)
	}
	switch {
	case broken > 0 || noKey > 0 || notAccepted > 0:
		st.State = setup.StatePartial
		var p []string
		if broken > 0 {
			p = append(p, plural(broken, "profile does", "profiles do")+" not load")
		}
		if noKey > 0 {
			p = append(p, plural(noKey, "profile has", "profiles have")+" no API key")
		}
		if notAccepted > 0 {
			p = append(p, plural(notAccepted, "profile waits", "profiles wait")+" for envmgr config accept")
		}
		st.Summary = strings.Join(p, "; ")
	case unknownKey > 0:
		st.State, st.Summary = setup.StateUnknown, "could not tell whether "+plural(unknownKey, "profile has", "profiles have")+" an API key"
	case readable == 0:
		st.State, st.Summary = setup.StateTodo, "no profiles"
	case notFetched > 0:
		st.State, st.Summary = setup.StateTodo, plural(notFetched, "profile was", "profiles were")+" not fetched from the config server on this machine yet"
	default:
		st.State, st.Summary = setup.StateDone, plural(readable, "profile", "profiles")
	}
	if first != "" {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateDone, Item: "activate",
			Detail: "setup cannot change this shell; to use a profile here: " + activationLine(env, first)})
	}
	return st, ctx.Err()
}

// parentFinding is the finding of a source a parent set: "set by your
// parent; key for exactly <app>/<env>: stored|missing; accepted|not
// accepted". The key state is the login record only; the wizard never
// fetches such a source.
func (s *Profiles) parentFinding(env *setup.Env, f *setup.Finding, name string, src profile.Source, marked bool, noKey, notAccepted *int) string {
	key, accepted := "stored", "accepted"
	if parentKey(env, src) == keyMissing {
		key = "missing"
		*noKey++
		f.State, f.Fix = setup.StatePartial, loginCommand(name)
	}
	if marked {
		accepted = "not accepted (`envmgr config accept " + name + "`)"
		if f.Fix == "" {
			*notAccepted++
			f.State, f.Fix = setup.StatePartial, "envmgr config accept "+name
		}
	}
	return "set by your parent; key for exactly " + src.App + "/" + src.Env + ": " + key + "; " + accepted
}

// Prepare: under --yes and --plan nothing is asked and nothing is written
// (profiles lacking a key are listed through the findings). An attended run
// offers the menu when there is something to do, or when the step was named
// with --step on a done state.
func (s *Profiles) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	if env.PlanOnly || env.Unattended {
		return nil, s.unattended(env, st)
	}
	if st.State == setup.StateDone && !env.StepExplicit(setup.IDProfiles) {
		return nil, nil
	}
	return s.offer(ctx, env, st, ask)
}

// unattended is the --yes and --plan answer: a to-do is skipped (nothing is
// created or fetched without a person), anything else is decided by the
// state (done: already done; otherwise needs a person, with the findings'
// commands, a missing API key among them).
func (s *Profiles) unattended(env *setup.Env, st setup.Status) error {
	if st.State != setup.StateTodo {
		return nil
	}
	mode := "--yes"
	if env.PlanOnly {
		mode = "--plan"
	}
	if names, err := env.Store.List(); err == nil && len(names) == 0 {
		return skipf("%s creates no profile; run envmgr setup in a terminal, or: envmgr set <profile> <VAR> <value>", mode)
	}
	return skipf("%s fetches nothing; run envmgr setup --step profiles in a terminal, or envmgr use <profile>", mode)
}

// resumeItem is a config-server profile with a part left to do: its API key
// (then one fetch), or only the fetch.
type resumeItem struct {
	name    string
	src     profile.Source
	needKey bool
}

func (r resumeItem) label() string {
	if r.needKey {
		return "finish " + r.name + ": store its API key, then fetch it once"
	}
	return "finish " + r.name + ": fetch it once (not fetched on this machine yet)"
}

// resumable lists the config-server profiles with a missing part.
func (s *Profiles) resumable(ctx context.Context, env *setup.Env) []resumeItem {
	names, err := env.Store.List()
	if err != nil {
		return nil
	}
	var out []resumeItem
	for _, name := range names {
		p, err := env.Store.Get(name)
		if err != nil || p.Source == nil || p.SourceFromParent {
			// The wizard never fetches a source a parent set.
			continue
		}
		switch state, _, _ := s.d.lookupKey(ctx, *p.Source); state {
		case keyMissing:
			out = append(out, resumeItem{name: name, src: *p.Source, needKey: true})
		case keyFound:
			if !fetched(env, *p.Source) {
				out = append(out, resumeItem{name: name, src: *p.Source})
			}
		}
	}
	return out
}

// offer is the menu, repeated until "done". Every answer only plans: nothing
// is written before the person confirms the whole preview.
func (s *Profiles) offer(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	v := &profileView{store: env.Store, over: map[string]profile.Profile{}}
	op := &profilesOp{d: s.d, env: env}
	resume := s.resumable(ctx, env)
	for {
		choices := []setup.Choice{
			{Key: "1", Label: "a profile with a variable (stored as plain text)"},
			{Key: "2", Label: "a profile from a config server"},
			{Key: "3", Label: "a variable that reads a gopass secret (the value stays in gopass)"},
		}
		var open []resumeItem
		for _, r := range resume {
			if !op.plansConfig(r.name) {
				open = append(open, r)
			}
		}
		for i, r := range open {
			choices = append(choices, setup.Choice{Key: strconv.Itoa(4 + i), Label: r.label()})
		}
		choices = append(choices, setup.Choice{Key: "d", Label: "done"})
		text := "Add to your profiles?"
		if n := len(op.changes); n > 0 {
			text = plural(n, "change", "changes") + " planned (nothing is saved before you confirm). Add more?"
		}
		k, err := ask.Choose(ctx, setup.Question{ID: qProfilesAction, Text: text}, choices)
		if err != nil {
			return nil, err
		}
		if k == "d" {
			break
		}
		var c change
		switch k {
		case "1":
			c, err = s.askLiteral(ctx, v, ask)
		case "2":
			c, err = s.askConfig(ctx, env, v, ask, op, nil)
		case "3":
			c, err = s.askReference(ctx, env, v, ask, op)
		default:
			i, _ := strconv.Atoi(k)
			r := open[i-4]
			c, err = s.askConfig(ctx, env, v, ask, op, &r)
		}
		switch {
		case err == nil:
		case errors.Is(err, setup.ErrSkip) && !errors.Is(err, setup.ErrQuit) && ctx.Err() == nil:
			// Three invalid answers at one question: that offer only.
			note(ask, "Not added (%s).", err.Error())
			continue
		default:
			return nil, err
		}
		if c != nil {
			op.add(c)
		}
	}
	if len(op.actions()) == 0 {
		if len(op.leftovers()) > 0 {
			return nil, &setup.PersonNeeded{Reason: "a person must finish this", Leftovers: op.leftovers()}
		}
		if st.State == setup.StateTodo {
			return nil, skipf("nothing was added")
		}
		return nil, nil
	}
	return op, nil
}

// --- questions ------------------------------------------------------------

// The validators never repeat the answer: an API key pasted at the wrong
// prompt must not be shown back.

func validProfileName(v string) error {
	switch {
	case v == "":
		return errors.New("a profile name is needed")
	case !profile.ValidName(v):
		return errors.New("that is not a usable profile name (letters, digits, '_', '.', '-'; it starts with a letter or digit; up to 64 characters)")
	}
	return nil
}

func validVarName(v string) error {
	switch {
	case v == "":
		return errors.New("a variable name is needed")
	case !profile.ValidVar(v):
		return errors.New("that is not a usable variable name (letters, digits and '_'; it does not start with a digit)")
	case shell.Reserved(v):
		return errors.New("names starting with ENVMGR_ are reserved for envmgr")
	}
	return nil
}

func validValue(v string) error {
	if v == "" {
		return errors.New("a value is needed (for an empty one: envmgr set <profile> <VAR> \"\")")
	}
	return nil
}

func validGopassPath(v string) error {
	if err := (profile.SecretRef{Provider: profile.ProviderGopass, Path: v}).Validate(); err != nil {
		return errors.New("a gopass path is needed, as gopass ls shows it")
	}
	return nil
}

func validField(v string) error {
	if strings.HasPrefix(v, "-") {
		return errors.New("a field name cannot start with \"-\"")
	}
	return nil
}

func validServer(v string) error {
	if _, err := configsrc.NormalizeServer(v); err != nil {
		return errors.New("that is not a usable config server address: https://host (plain http only for localhost), without a user name, query or fragment")
	}
	return nil
}

func validTarget(v string) error {
	if _, _, err := configsrc.ParseTarget(v); err != nil {
		return errors.New("expected <app>/<env>, e.g. billing-service/dev (letters, digits, '.', '_', '-')")
	}
	return nil
}

// askName asks for a profile name and returns it with the profile as
// planned so far; a profile that does not load is refused with a note.
func (s *Profiles) askName(ctx context.Context, v *profileView, ask setup.Asker) (string, profile.Profile, bool, bool, error) {
	text := "Profile name"
	if names := v.names(); len(names) > 0 {
		if len(names) > 5 {
			names = append(names[:5], "...")
		}
		text += " (new, or one of: " + strings.Join(names, ", ") + ")"
	}
	name, err := ask.Input(ctx, setup.Question{ID: qProfilesName, Text: text}, "", validProfileName)
	if err != nil {
		return "", profile.Profile{}, false, false, err
	}
	p, found, err := v.get(name)
	if err != nil {
		note(ask, "Profile %s does not load (%v): correct %s by hand first.", name, err, filepath.Join(v.store.Dir, "profiles", name+".json"))
		return name, p, found, false, nil
	}
	return name, p, found, true, nil
}

// confirmReplace asks before a write replaces what a variable holds now.
func confirmReplace(ctx context.Context, ask setup.Asker, name string, was profileops.Previous) (bool, error) {
	if was.Empty() {
		return true, nil
	}
	ok, err := ask.Confirm(ctx, setup.Question{ID: qProfilesReplace, Text: fmt.Sprintf("Profile %s already has %s. Replace it?", name, describePrevious(was))})
	if err == nil && !ok {
		note(ask, "Kept as it is.")
	}
	return ok, err
}

// describePrevious names what a write replaces (names only, never values).
func describePrevious(was profileops.Previous) string {
	var parts []string
	for _, l := range was.Literals {
		parts = append(parts, l+" (a value)")
	}
	for _, r := range was.Refs {
		parts = append(parts, r.Name+" (reads "+r.Ref.Describe()+")")
	}
	return strings.Join(parts, " and ")
}

func (s *Profiles) askLiteral(ctx context.Context, v *profileView, ask setup.Asker) (change, error) {
	name, p, found, ok, err := s.askName(ctx, v, ask)
	if err != nil || !ok {
		return nil, err
	}
	key, err := ask.Input(ctx, setup.Question{ID: qProfilesVar, Text: "Variable name"}, "", validVarName)
	if err != nil {
		return nil, err
	}
	value, err := ask.Input(ctx, setup.Question{ID: qProfilesValue,
		Text: "Value of " + key + " (stored as plain text in the profile file; for a password or token, choose 3 and keep it in gopass)"}, "", validValue)
	if err != nil {
		return nil, err
	}
	was := profileops.ReplacedByLiteral(p, key)
	if ok, err := confirmReplace(ctx, ask, name, was); err != nil || !ok {
		return nil, err
	}
	v.setLiteral(p, key)
	return &literalChange{profile: name, key: key, value: value, expect: was, create: !found}, nil
}

func (s *Profiles) askReference(ctx context.Context, env *setup.Env, v *profileView, ask setup.Asker, op *profilesOp) (change, error) {
	name, p, found, ok, err := s.askName(ctx, v, ask)
	if err != nil || !ok {
		return nil, err
	}
	if found && p.RemoteWritten {
		// The wizard never offers to accept such a profile: a parent chose
		// its values, which could send the secret elsewhere. A source the
		// parent set refuses --accept-parent-values too (G3-21): there the
		// way is `envmgr config accept`.
		if p.Source != nil && p.SourceFromParent {
			note(ask, "Profile %s was written by another machine (a parent): setup adds no secret reference to it. %s", name, (&profileops.ParentSourceError{Profile: name}).Error())
			op.refused = append(op.refused, setup.Leftover{Text: "profile " + name + " has a config-server source set by your parent: review and accept its values before adding a secret reference", Command: "envmgr config accept " + name})
			return nil, nil
		}
		note(ask, "Profile %s was written by another machine (a parent): setup adds no secret reference to it. Review it with envmgr profile show %s --reveal; to add one after that: envmgr secrets ref %s <VAR> <path> --accept-parent-values", name, name, name)
		op.refused = append(op.refused, setup.Leftover{Text: "profile " + name + " was written by another machine: review it before adding a secret reference", Command: "envmgr profile show " + name + " --reveal"})
		return nil, nil
	}
	key, err := ask.Input(ctx, setup.Question{ID: qProfilesVar, Text: "Variable name"}, "", validVarName)
	if err != nil {
		return nil, err
	}
	path, err := ask.Input(ctx, setup.Question{ID: qProfilesPath, Text: "gopass path of the secret (as gopass ls shows it, with / between folders)"}, "", validGopassPath)
	if err != nil {
		return nil, err
	}
	if strings.Contains(path, `\`) {
		note(ask, `gopass paths use "/" between folders, not "\".`)
	}
	field, err := ask.Input(ctx, setup.Question{ID: qProfilesField, Text: "Field to read (empty: the password, the first line)"}, "", validField)
	if err != nil {
		return nil, err
	}
	ref := profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}
	was := profileops.ReplacedByReference(p, key)
	if ok, err := confirmReplace(ctx, ask, name, was); err != nil || !ok {
		return nil, err
	}
	v.setReference(p, key, ref)
	return &referenceChange{profile: name, key: key, ref: ref, expect: was, create: !found, listing: s.listing(ctx, env, op, path)}, nil
}

// listing says whether path is in `gopass ls --flat` (names only, nothing is
// decrypted). Like `secrets ref`, a path that is not listed is saved anyway.
func (s *Profiles) listing(ctx context.Context, env *setup.Env, op *profilesOp, path string) string {
	if env.ProgramsNotAllowed {
		return "not checked in gopass (not run as administrator)"
	}
	if op.paths == nil {
		paths, st := secretcheck.Paths(ctx, env.Secrets)
		op.paths, op.pathState = map[string]bool{}, st
		for _, p := range paths {
			op.paths[p] = true
		}
	}
	switch {
	case op.pathState.State != secretcheck.Ready:
		return "not checked in gopass (" + op.pathState.State.String() + "); saved anyway"
	case !op.paths[path]:
		return "gopass ls does not list it now; saved anyway, in case the store is synced later"
	}
	return ""
}

// defaultServer is the server address offered by default: $ENVMGR_CONFIG_URL
// in its normalized form (which holds no user name, query or fragment), or
// nothing when the address rules refuse it (it is then never shown).
func defaultServer(env *setup.Env, ask setup.Asker) string {
	raw := strings.TrimSpace(getenv(env)(configsrc.EnvServer))
	if raw == "" {
		return ""
	}
	norm, err := configsrc.NormalizeServer(raw)
	if err != nil {
		note(ask, "$%s is set but is not a usable address (https://host, plain http only for localhost, without a user name, query or fragment): type the address.", configsrc.EnvServer)
		return ""
	}
	return norm
}

// askConfig plans a config-server profile, part by part: the source (asked,
// or taken from resume), the API key when none is found (hidden input), and
// one fetch when it was not fetched on this machine yet. An answer for a
// profile that already has a config-server change planned in this batch
// replaces it (re-entering the offer fixes a typo), starting again from the
// profile as it was before that change.
func (s *Profiles) askConfig(ctx context.Context, env *setup.Env, v *profileView, ask setup.Asker, op *profilesOp, resume *resumeItem) (change, error) {
	c := &configChange{}
	if resume != nil {
		c.profile, c.src = resume.name, resume.src
		was := resume.src
		c.before = &was
	} else {
		name, p, _, ok, err := s.askName(ctx, v, ask)
		if err != nil || !ok {
			return nil, err
		}
		cur := p.Source
		if prior := op.configFor(name); prior != nil {
			cur = prior.before
		}
		server, err := ask.Input(ctx, setup.Question{ID: qProfilesServer, Text: "Config server address"}, defaultServer(env, ask), validServer)
		if err != nil {
			return nil, err
		}
		target, err := ask.Input(ctx, setup.Question{ID: qProfilesTarget, Text: "App and environment, as <app>/<env>"}, "", validTarget)
		if err != nil {
			return nil, err
		}
		norm, _ := configsrc.NormalizeServer(server)
		app, envName, _ := configsrc.ParseTarget(target)
		c.profile = name
		c.src = profile.Source{Type: profile.SourceConfigServer, Server: norm, App: app, Env: envName}
		// A source a parent set, as the profile is on disk (SetSource sees
		// that): an equal one plans nothing (KeepSame keeps the mark: no key
		// question, no verify, no record); another one waits while the
		// profile is marked (ParentValuesError, decision G3-20).
		if stored, err := env.Store.Get(name); err == nil && stored.Source != nil && stored.SourceFromParent {
			switch {
			case *stored.Source == c.src:
				note(ask, "%s", parentSourceHint(name, c.src))
				op.dropConfig(name, v)
				return nil, nil
			case stored.RemoteWritten:
				note(ask, "%s", (&profileops.ParentValuesError{Profile: name}).Error())
				op.dropConfig(name, v)
				return nil, nil
			}
		}
		if cur != nil {
			was := *cur
			c.before = &was
		}
		switch {
		case cur != nil && *cur == c.src:
			// The source part is in place already.
		case cur != nil:
			ok, err := ask.Confirm(ctx, setup.Question{ID: qProfilesSource, Text: fmt.Sprintf("Profile %s already pulls from %s %s/%s. Replace its source with %s %s/%s? (its own variables are kept)",
				name, redact(cur.Server), cur.App, cur.Env, redact(norm), app, envName)})
			if err != nil {
				return nil, err
			}
			if !ok {
				note(ask, "Kept its source.")
				op.dropConfig(name, v)
				return nil, nil
			}
			c.setSource, c.replace, c.expect = true, true, c.before
		default:
			c.setSource = true
		}
	}

	// The leftovers are built before anything is written: `--profile` only
	// where the profile already holds exactly this source.
	login := typedLoginCommand(c.src)
	if c.before != nil && *c.before == c.src {
		login = loginCommand(c.profile)
	}
	switch state, _, kerr := s.d.lookupKey(ctx, c.src); state {
	case keyFound:
		c.verify = c.setSource || !fetched(env, c.src)
	case keyMissing:
		key, err := ask.Secret(ctx, setup.Question{ID: qProfilesKey,
			Text: fmt.Sprintf("API key for %s/%s on %s (a read-only key is enough; it is saved in the OS credential store, never in the profile)", c.src.App, c.src.Env, redact(c.src.Server))})
		var pn *setup.PersonNeeded
		switch {
		case errors.As(err, &pn):
			c.left = append(c.left, setup.Leftover{Text: "store the API key for " + c.src.App + "/" + c.src.Env + " where input can be hidden (" + pn.Reason + "), or set $" + configsrc.EnvAPIKey, Command: login})
		case err != nil:
			return nil, err
		case strings.TrimSpace(key) == "":
			note(ask, "No key given: none will be stored.")
			c.left = append(c.left, setup.Leftover{Text: "store the API key for " + c.src.App + "/" + c.src.Env, Command: login})
		default:
			c.apiKey, c.storeKey, c.verify = strings.TrimSpace(key), true, true
		}
	default:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c.left = append(c.left, setup.Leftover{Text: "could not tell whether an API key is stored for " + c.src.App + "/" + c.src.Env + " (" + kerr.Error() + ")", Command: login})
	}
	if !c.setSource && !c.storeKey && !c.verify && len(c.left) == 0 {
		note(ask, "Profile %s already pulls from %s %s/%s, has its API key and was fetched: nothing to do.", c.profile, redact(c.src.Server), c.src.App, c.src.Env)
		op.dropConfig(c.profile, v)
		return nil, nil
	}
	v.setSource(c.profile, c.src)
	return c, nil
}

// --- the planned profiles -------------------------------------------------

// profileView is the profiles as they will be once the planned changes are
// saved: what a later question in the same run must see.
type profileView struct {
	store *profile.Store
	over  map[string]profile.Profile
}

func (v *profileView) get(name string) (profile.Profile, bool, error) {
	if p, ok := v.over[name]; ok {
		return p, true, nil
	}
	p, err := v.store.Get(name)
	switch {
	case errors.Is(err, profile.ErrNotFound):
		return profile.Profile{Name: name}, false, nil
	case err != nil:
		return profile.Profile{}, false, err
	}
	return p, true, nil
}

func (v *profileView) names() []string {
	seen := map[string]bool{}
	var out []string
	if names, err := v.store.List(); err == nil {
		for _, n := range names {
			seen[n] = true
			out = append(out, n)
		}
	}
	for n := range v.over {
		if !seen[n] {
			out = append(out, n)
		}
	}
	return out
}

func clone(p profile.Profile) profile.Profile {
	p.Vars, p.Secrets = maps.Clone(p.Vars), maps.Clone(p.Secrets)
	if p.Source != nil {
		s := *p.Source
		p.Source = &s
	}
	return p
}

// setLiteral plans key as a literal (only names matter here: no value is
// kept in the view).
func (v *profileView) setLiteral(p profile.Profile, key string) {
	p = clone(p)
	_, refs := p.SameVariable(key)
	for _, r := range refs {
		delete(p.Secrets, r)
	}
	if p.Vars == nil {
		p.Vars = map[string]string{}
	}
	p.Vars[key] = ""
	v.over[p.Name] = p
}

func (v *profileView) setReference(p profile.Profile, key string, ref profile.SecretRef) {
	p = clone(p)
	literals, refs := p.SameVariable(key)
	for _, l := range literals {
		delete(p.Vars, l)
	}
	for _, r := range refs {
		delete(p.Secrets, r)
	}
	if p.Secrets == nil {
		p.Secrets = map[string]profile.SecretRef{}
	}
	p.Secrets[key] = ref
	v.over[p.Name] = p
}

func (v *profileView) setSource(name string, src profile.Source) { v.setSourceTo(name, &src) }

// setSourceTo plans src (nil: none) as the profile's source.
func (v *profileView) setSourceTo(name string, src *profile.Source) {
	p, _, err := v.get(name)
	if err != nil {
		return
	}
	p = clone(p)
	p.Name, p.Source = name, nil
	if src != nil {
		s := *src
		p.Source = &s
	}
	v.over[name] = p
}
