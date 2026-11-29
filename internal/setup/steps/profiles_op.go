package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// change is one planned profile write of the profiles step.
type change interface {
	// actions are its preview lines (none: it only carries leftovers).
	actions(env *setup.Env) []setup.Action
	// apply does it through internal/profileops, checking again what the
	// preview relied on. It returns what changed and what a person must do.
	apply(ctx context.Context, r *profilesRun) (changed []string, left []setup.Leftover, err error)
	// profileName is the profile it writes.
	profileName() string
}

// profilesRun is what a change needs while the operation runs.
type profilesRun struct {
	d   *deps
	env *setup.Env
	out io.Writer
}

// profilesOp is every change planned in one offer loop, applied in order.
type profilesOp struct {
	d       *deps
	env     *setup.Env
	changes []change
	refused []setup.Leftover // remote-written profiles the person tried to use

	// gopass ls --flat, read once per Prepare (names only).
	paths     map[string]bool
	pathState secretcheck.StoreStatus
}

// plansConfig reports whether a config-server change of name is planned.
func (o *profilesOp) plansConfig(name string) bool {
	for _, c := range o.changes {
		if cc, ok := c.(*configChange); ok && cc.profile == name {
			return true
		}
	}
	return false
}

func (o *profilesOp) actions() []setup.Action {
	var acts []setup.Action
	for _, c := range o.changes {
		acts = append(acts, c.actions(o.env)...)
	}
	return acts
}

// leftovers is what a person must do whatever is run: keys that could not be
// asked here, profiles refused for a secret reference.
func (o *profilesOp) leftovers() []setup.Leftover {
	left := append([]setup.Leftover(nil), o.refused...)
	for _, c := range o.changes {
		if cc, ok := c.(*configChange); ok {
			left = append(left, cc.left...)
		}
	}
	return left
}

func (o *profilesOp) Preview() []setup.Action { return o.actions() }

func (o *profilesOp) Confirmation() setup.Question {
	return setup.Question{ID: qProfilesConfirm, Text: "Save these profile changes?"}
}

// Run applies the changes in order. A change that fails is reported and the
// others still run; a cancelled context starts nothing more.
func (o *profilesOp) Run(ctx context.Context, term setup.IO) setup.Result {
	r := &profilesRun{d: o.d, env: o.env, out: term.Err}
	var res setup.Result
	var errs []error
	touched := map[string]bool{}
	var order []string
	for _, c := range o.changes {
		if ctx.Err() != nil {
			res.Outcome, res.Err = setup.Interrupted, errors.New("interrupted: the remaining profile changes were not made")
			res.Leftovers = append(res.Leftovers, o.refused...)
			return res
		}
		changed, left, err := c.apply(ctx, r)
		res.Changed = append(res.Changed, changed...)
		res.Leftovers = append(res.Leftovers, left...)
		if err != nil {
			errs = append(errs, err)
		}
		if len(changed) > 0 && !touched[c.profileName()] {
			touched[c.profileName()] = true
			order = append(order, c.profileName())
		}
	}
	res.Leftovers = append(res.Leftovers, o.refused...)
	for _, name := range order {
		fmt.Fprintf(term.Err, "  setup cannot change this shell; to use %s here: %s\n", printable(name), printable(activationLine(o.env, name)))
	}
	switch {
	case ctx.Err() != nil:
		res.Outcome, res.Err = setup.Interrupted, errors.New("interrupted: not every profile change was made")
	case len(errs) > 0:
		res.Outcome, res.Err = setup.Failed, errors.Join(errs...)
	case len(res.Leftovers) > 0:
		res.Outcome, res.Err = setup.NeedsPerson, errors.New("some of it needs a person")
	default:
		res.Outcome = setup.Done
	}
	return res
}

// --- a literal -------------------------------------------------------------

type literalChange struct {
	profile, key string
	value        string // never shown: previews say <value>
	expect       profileops.Previous
	create       bool
}

func (c *literalChange) profileName() string { return c.profile }

func (c *literalChange) actions(env *setup.Env) []setup.Action {
	what := "Set " + c.key + " in profile " + c.profile
	if c.create {
		what = "Create profile " + c.profile + " with " + c.key
	}
	what += " (stored as plain text in the profile file)"
	if !c.expect.Empty() {
		what += "; replaces " + describePrevious(c.expect)
	}
	return []setup.Action{{Summary: what, Command: []string{"envmgr", "set", c.profile, c.key, "<value>"}, Elevated: elevated(env)}}
}

func (c *literalChange) apply(ctx context.Context, r *profilesRun) ([]string, []setup.Leftover, error) {
	_, err := profileops.SetLiteral(r.env.Store, c.profile, c.key, c.value, profileops.LiteralOptions{Check: profileops.LiteralUnchanged(c.key, c.expect)})
	c.value = ""
	if err != nil {
		return nil, nil, fmt.Errorf("profile %s: %s was not set: %w", c.profile, c.key, err)
	}
	return []string{"profile " + c.profile + ": " + c.key + " set"}, nil, nil
}

// --- a secret reference ----------------------------------------------------

type referenceChange struct {
	profile, key string
	ref          profile.SecretRef
	expect       profileops.Previous
	create       bool
	listing      string // a note on `gopass ls`, "" when listed
}

func (c *referenceChange) profileName() string { return c.profile }

func (c *referenceChange) actions(env *setup.Env) []setup.Action {
	what := "Make " + c.key + " of profile " + c.profile + " read " + c.ref.Describe() + " at activation (nothing is read now)"
	if c.create {
		what = "Create profile " + c.profile + " with " + c.key + " reading " + c.ref.Describe() + " at activation (nothing is read now)"
	}
	if !c.expect.Empty() {
		what += "; replaces " + describePrevious(c.expect)
	}
	if c.listing != "" {
		what += "; " + c.listing
	}
	cmd := []string{"envmgr", "secrets", "ref", c.profile, c.key, c.ref.Path}
	if c.ref.Field != "" {
		cmd = append(cmd, "--field", c.ref.Field)
	}
	return []setup.Action{{Summary: what, Command: cmd, Elevated: elevated(env)}}
}

func (c *referenceChange) apply(ctx context.Context, r *profilesRun) ([]string, []setup.Leftover, error) {
	// Never AcceptParentValues: a profile marked meanwhile is refused here too.
	_, err := profileops.SaveReference(r.env.Store, c.profile, c.key, c.ref, profileops.ReferenceOptions{Check: profileops.ReferenceUnchanged(c.key, c.expect)})
	if errors.Is(err, profile.ErrRemoteWritten) {
		return nil, []setup.Leftover{{Text: "profile " + c.profile + " was written by another machine: review it before adding a secret reference", Command: "envmgr profile show " + c.profile + " --reveal"}},
			fmt.Errorf("profile %s is marked as written by another machine; %s was not saved", c.profile, c.key)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("profile %s: %s was not saved: %w", c.profile, c.key, err)
	}
	return []string{"profile " + c.profile + ": " + c.key + " reads " + c.ref.Describe()}, nil, nil
}

// --- a config-server profile ----------------------------------------------

// configChange is the three parts of a config-server profile; each is done
// only when it is missing.
type configChange struct {
	profile string
	src     profile.Source

	setSource bool
	replace   bool            // the profile had another source (the same choice as --force)
	expect    *profile.Source // the source when the person chose (nil: none)

	storeKey bool
	apiKey   string // never shown, never in an error; dropped after Run

	verify bool
	left   []setup.Leftover // what could not be done here (the key)
}

func (c *configChange) profileName() string { return c.profile }

func (c *configChange) target() string { return c.src.App + "/" + c.src.Env }

func (c *configChange) actions(env *setup.Env) []setup.Action {
	el := elevated(env)
	server := redact(c.src.Server)
	add := []string{"envmgr", "profile", "add", c.profile, "--from-config", c.target(), "--server", server}
	var acts []setup.Action
	if c.setSource {
		what := "Make profile " + c.profile + " pull its variables from " + server + " " + c.target() + " (the API key is never stored in the profile)"
		cmd := append(append([]string(nil), add...), "--no-verify")
		if c.replace {
			what = "Replace the source of profile " + c.profile + " (" + redact(c.expect.Server) + " " + c.expect.App + "/" + c.expect.Env + ") with " + server + " " + c.target() + "; its own variables are kept"
			cmd = append(cmd, "--force")
		}
		acts = append(acts, setup.Action{Summary: what, Command: cmd, Elevated: el})
	}
	if c.storeKey {
		acts = append(acts, setup.Action{Summary: "Save the API key for " + c.target() + " on " + server + " in the OS credential store (not shown)",
			Command: []string{"envmgr", "config", "login", c.target(), "--server", server}, Elevated: el})
	}
	if c.verify {
		acts = append(acts, setup.Action{Summary: "Fetch " + c.target() + " from " + server + " once to check the key (a copy is kept for offline use; no value is shown)",
			Command: append(append([]string(nil), add...), "--force"), Network: true, Elevated: el})
	}
	return acts
}

func (c *configChange) apply(ctx context.Context, r *profilesRun) ([]string, []setup.Leftover, error) {
	var changed []string
	left := append([]setup.Leftover(nil), c.left...)
	login := loginCommand(c.src)
	if c.setSource {
		_, err := profileops.SetSource(r.env.Store, c.profile, c.src, profileops.SourceOptions{Force: c.replace, KeepSame: true, Check: profileops.SourceUnchanged(c.expect)})
		if err != nil {
			c.apiKey = ""
			return nil, left, fmt.Errorf("profile %s: the source was not saved (nothing else was done for it): %w", c.profile, err)
		}
		changed = append(changed, "profile "+c.profile+": pulls from "+redact(c.src.Server)+" "+c.target())
	}
	if c.storeKey {
		key := c.apiKey
		c.apiKey = ""
		switch state, _, _ := r.d.lookupKey(ctx, c.src); state {
		case keyFound:
			// Stored meanwhile (another envmgr, or the person): kept.
			fmt.Fprintf(r.out, "  An API key for %s was stored meanwhile: kept, the one typed here was not saved.\n", printable(c.target()))
		default:
			if err := r.d.saveKey(c.src.Server, c.src.App, c.src.Env, key); err != nil {
				msg := err.Error()
				if len(key) > 0 {
					msg = strings.ReplaceAll(msg, key, "[redacted]")
				}
				left = append(left, setup.Leftover{Text: "store the API key for " + c.target(), Command: login})
				return changed, left, fmt.Errorf("profile %s: the API key was not saved: %s", c.profile, msg)
			}
			changed = append(changed, "API key for "+c.target()+" saved in the OS credential store")
		}
	}
	if c.verify {
		if ctx.Err() != nil {
			return changed, left, fmt.Errorf("profile %s was not fetched: %w", c.profile, ctx.Err())
		}
		p, err := r.env.Store.Get(c.profile)
		if err != nil {
			return changed, left, fmt.Errorf("profile %s cannot be read to fetch it: %w", c.profile, err)
		}
		n, err := r.d.verify(ctx, r.env, p, r.out)
		if err != nil {
			return changed, left, fmt.Errorf("profile %s was saved, but fetching it failed: %w", c.profile, err)
		}
		changed = append(changed, fmt.Sprintf("profile %s: fetched %s (cached for offline use)", c.profile, plural(n, "variable", "variables")))
	}
	return changed, left, nil
}
