package mcpview

import (
	"context"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Scopes of envmgr_profile_preview_use.
const (
	ScopeEnv   = "env"
	ScopeHosts = "hosts"
	ScopeAll   = "all"
)

// Values of PreviewUseOut.RemoteNames.
const (
	RemoteNamesUnknown = "unknown"
	RemoteNamesNone    = "none"
)

// previewNote is the fixed note of every preview. It holds no command to run.
const previewNote = "Preview only: nothing was changed and values are never shown. " +
	"An MCP server cannot change the environment of your shell or the agent's shell. " +
	"Names are computed for a fresh shell with no profile active."

// PreviewUseIn is the input of envmgr_profile_preview_use.
type PreviewUseIn struct {
	Name  string `json:"name" jsonschema:"profile name, ^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$"`
	Scope string `json:"scope,omitempty" jsonschema:"env, hosts or all (default all)"`
}

// PreviewUseOut is the result of envmgr_profile_preview_use: variable names
// only, never values.
type PreviewUseOut struct {
	Name            string   `json:"name"`
	Set             []string `json:"set" jsonschema:"variables activation would set, sorted"`
	Unset           []string `json:"unset" jsonschema:"variables activation would unset, sorted"`
	Reserved        []string `json:"reserved" jsonschema:"envmgr's own ENVMGR_ state variables activation would touch, sorted"`
	HostsWouldApply bool     `json:"hostsWouldApply" jsonschema:"activation would apply hosts entries"`
	RemoteNames     string   `json:"remoteNames" jsonschema:"unknown when a config server adds names that need a fetch, else none"`
	Note            string   `json:"note"`
}

// PreviewUse lists the names `envmgr use` would set and unset for a profile
// in a fresh shell (envmgr_profile_preview_use). It reads the profile with
// Store.Get only and never looks at the process environment; secret
// references and config-server variables are not resolved.
func PreviewUse(ctx context.Context, env Env, in PreviewUseIn) (PreviewUseOut, *ToolError) {
	if e := ctxErr(ctx); e != nil {
		return PreviewUseOut{}, e
	}
	scope := in.Scope
	if scope == "" {
		scope = ScopeAll
	}
	if scope != ScopeEnv && scope != ScopeHosts && scope != ScopeAll {
		return PreviewUseOut{}, Err(CodeInvalidArgument, "scope must be env, hosts or all")
	}
	p, e := loadProfile(env, in.Name)
	if e != nil {
		return PreviewUseOut{}, e
	}
	out := PreviewUseOut{
		Name:        p.Name,
		Set:         []string{},
		Unset:       []string{},
		Reserved:    []string{},
		RemoteNames: RemoteNamesNone,
		Note:        previewNote,
	}
	if scope != ScopeHosts {
		if e := previewEnvNames(p, &out); e != nil {
			return PreviewUseOut{}, e
		}
		if p.Source != nil {
			out.RemoteNames = RemoteNamesUnknown
		}
	}
	if scope != ScopeEnv {
		out.HostsWouldApply = len(p.Hosts) > 0
	}
	return out, nil
}

// emptyLookup is an environment with no variables: the preview never reads
// the process environment.
func emptyLookup(string) (string, bool) { return "", false }

// previewEnvNames fills Set, Unset and Reserved from shell.UseOps run on a
// copy of p whose every variable (literal or reference) has an empty
// placeholder value, so no value even reaches the ops.
func previewEnvNames(p profile.Profile, out *PreviewUseOut) *ToolError {
	names := allVarNames(p)
	for _, n := range names {
		if shell.Reserved(n) {
			return Err(CodeInvalidArgument, "envmgr use would refuse this profile: a variable uses the reserved ENVMGR_ prefix")
		}
	}
	shadow := profile.Profile{Name: p.Name, Vars: make(map[string]string, len(names))}
	for _, n := range names {
		shadow.Vars[n] = ""
	}
	ops, err := shell.UseOps(emptyLookup, shadow)
	if err != nil {
		return Err(CodeInvalidArgument, "envmgr use would refuse this profile (two variable names differ only by case, which is one variable on Windows)")
	}
	set, unset, reserved := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, op := range ops {
		switch {
		case shell.Reserved(op.Name):
			reserved[op.Name] = true
		case op.Unset:
			unset[op.Name] = true
		default:
			set[op.Name] = true
		}
	}
	out.Set = sortedKeys(set)
	out.Unset = sortedKeys(unset)
	out.Reserved = sortedKeys(reserved)
	return nil
}
