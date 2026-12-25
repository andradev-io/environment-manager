package remote

import (
	"context"
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// executeConfig runs config.attach and config.detach on the child (phase G,
// section 4.7). The child trusts nothing the hub checked; in order:
//
//  1. Job.Validate again (the attach rule: ValidAttachServer, the segment
//     rule, a valid profile name), else CodeInvalidRequest;
//  2. the local allowance t.Allowance(CapConfig) (re-reads parent.json:
//     the same credential, config in Allowed), else CodeNotGranted; a
//     binding that cannot be read answers CodeConfigFailed (the person took
//     nothing back, so the hub must not drop its mirror of the grant);
//  3. the role: RoleReadWrite, else CodeReadOnly;
//  4. one underSecretGuard: the store lock is taken once, the secret guard
//     runs (CodeSecretProfile), and the profile is read and written through
//     that profile.Locked with the pure helpers profile.AttachSource and
//     DetachSource. A store failure answers CodeConfigFailed with its fixed
//     text; the cause stays in this machine's agent log.
//
// Nothing is fetched and the credential store is never read: the answer's
// key state comes from the login record of the status file (files only).
// The answer carries no child text: every refusal is a code with the fixed
// text of ConfigErrorText.
func executeConfig(ctx context.Context, t Target, j Job) Result {
	if err := j.Validate(); err != nil {
		return configRefusal(CodeInvalidRequest)
	}
	if j.Op != OpConfigAttach && j.Op != OpConfigDetach {
		return Result{Code: CodeUnknownOperation, Error: fmt.Sprintf("unknown operation %q", j.Op)}
	}
	if t.Allowance == nil {
		return configRefusal(CodeNotGranted)
	}
	ok, err := t.Allowance(CapConfig)
	if err != nil {
		dotfilesLogf(ctx, "config job answered %s: the allowance could not be read: %s", CodeConfigFailed, allowanceProblem(err))
		return configRefusal(CodeConfigFailed)
	}
	if !ok {
		return configRefusal(CodeNotGranted)
	}
	if t.Role != RoleReadWrite {
		return configRefusal(CodeReadOnly)
	}
	if t.Store == nil {
		dotfilesLogf(ctx, "config job answered %s: this agent has no profile store", CodeConfigFailed)
		return configRefusal(CodeConfigFailed)
	}
	name := j.Args.Profile
	var res Result
	if j.Op == OpConfigAttach {
		res = underSecretGuard(t.Store, name, func(l profile.Locked) Result {
			return attachSource(ctx, t.Store.Dir, l, name, *j.Args.Config)
		})
	} else {
		res = underSecretGuard(t.Store, name, func(l profile.Locked) Result {
			return detachSource(ctx, l, name)
		})
	}
	if !res.OK && res.Code == "" && !res.NotFound {
		// underSecretGuard itself failed (the store lock could not be taken,
		// the folder cannot be read): a local fault, never the child's text.
		dotfilesLogf(ctx, "config job answered %s: the profile store could not be used: %s", CodeConfigFailed, dotfiles.Printable(res.Error))
		return configRefusal(CodeConfigFailed)
	}
	return res
}

// configRefusal is the answer of a refused config job: the code and its
// fixed text.
func configRefusal(code string) Result {
	return Result{Code: code, Error: ConfigErrorText(code)}
}

// configStoreFailed logs why the profile store failed (on this machine only)
// and answers CodeConfigFailed.
func configStoreFailed(ctx context.Context, what string, err error) Result {
	dotfilesLogf(ctx, "config job answered %s: %s: %s", CodeConfigFailed, what, dotfiles.Printable(err.Error()))
	return configRefusal(CodeConfigFailed)
}

// attachSource is config.attach under the store lock, after the secret
// guard (section 4.7 steps 5-8):
//   - a missing profile is created with no variables, the source set by the
//     parent and RemoteWritten;
//   - a profile with no source, or with a source the parent set, gets the
//     source with the mark and RemoteWritten; nothing is written when the
//     parent-set source was already the same (an accepted profile stays
//     accepted);
//   - a profile whose source the person set: equal, OK unchanged (the source
//     stays the person's); different, CodeSourceLocal, nothing written.
func attachSource(ctx context.Context, dir string, l profile.Locked, name string, target ConfigTarget) Result {
	src := profile.Source{Type: profile.SourceConfigServer, Server: target.Server, App: target.App, Env: target.Env}
	p, err := l.Get(name)
	switch {
	case errors.Is(err, profile.ErrNotFound):
		p = profile.Profile{Name: name}
	case err != nil:
		return configStoreFailed(ctx, "the profile could not be read", err)
	}
	if p.Source != nil && !p.SourceFromParent {
		if *p.Source != src {
			return configRefusal(CodeSourceLocal)
		}
		return Result{OK: true, Config: &ConfigResult{
			Changed:  false,
			SetBy:    ConfigSetByLocal,
			KeyState: answerKeyState(localKeyState(dir, src)),
		}}
	}
	changed := p.AttachSource(src, true)
	if changed {
		p.RemoteWritten = true
		if err := l.Save(p); err != nil {
			return configStoreFailed(ctx, "the profile could not be written", err)
		}
	}
	return Result{OK: true, Config: &ConfigResult{
		Changed:     changed,
		SetBy:       ConfigSetByParent,
		KeyState:    parentKeyState(dir, src),
		NeedsAccept: p.RemoteWritten,
	}}
}

// detachSource is config.detach under the store lock, after the secret
// guard: a missing profile answers not found, a profile without a source OK
// unchanged; otherwise the source and its mark go, the profile is marked
// RemoteWritten (a parent changed it), and its variables and hosts stay.
func detachSource(ctx context.Context, l profile.Locked, name string) Result {
	p, err := l.Get(name)
	switch {
	case errors.Is(err, profile.ErrNotFound):
		return Result{NotFound: true, Error: ConfigErrorText(configCodeNotFound)}
	case err != nil:
		return configStoreFailed(ctx, "the profile could not be read", err)
	}
	if !p.DetachSource() {
		return Result{OK: true, Config: &ConfigResult{Changed: false}}
	}
	p.RemoteWritten = true
	if err := l.Save(p); err != nil {
		return configStoreFailed(ctx, "the profile could not be written", err)
	}
	return Result{OK: true, Config: &ConfigResult{Changed: true}}
}

// answerKeyState maps a key state onto the two values an attach answer may
// carry: stored, or missing for every other state (env and unknown included:
// the panel shows the person-set texts from the next inventory).
func answerKeyState(state string) string {
	if state == configsrc.KeyStored {
		return configsrc.KeyStored
	}
	return configsrc.KeyMissing
}

// configJobLine is the agent's log line of a config job: the op, the profile,
// ok, changed and the code; never the server, the app or the env (the
// profile file holds them).
func configJobLine(job Job, res Result) string {
	changed := res.Config != nil && res.Config.Changed
	return fmt.Sprintf("parent op=%s profile=%q ok=%v changed=%v code=%s", job.Op, job.Args.Profile, res.OK, changed, res.Code)
}
