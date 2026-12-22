package mcpview

import (
	"context"
	"runtime"
	"sort"

	"github.com/andradev-io/environment-manager/internal/buildinfo"
)

// OverviewIn is the (empty) input of envmgr_overview.
type OverviewIn struct{}

// OverviewOut is the result of envmgr_overview.
type OverviewOut struct {
	Version      string         `json:"version" jsonschema:"envmgr version (dev for an unstamped build)"`
	OS           string         `json:"os" jsonschema:"operating system (GOOS)"`
	Arch         string         `json:"arch" jsonschema:"CPU architecture (GOARCH)"`
	Selected     *SelectionView `json:"selected" jsonschema:"the machine-wide selection, or null"`
	ProfileCount int            `json:"profileCount" jsonschema:"number of profiles in the store"`
	Grants       []string       `json:"grants" jsonschema:"opt-in grants that are on, sorted"`
}

// Overview returns the version, platform, selection, profile count and the
// grants that are on (envmgr_overview).
func Overview(ctx context.Context, env Env, _ OverviewIn) (OverviewOut, *ToolError) {
	if e := ctxErr(ctx); e != nil {
		return OverviewOut{}, e
	}
	out := OverviewOut{
		Version: buildinfo.Version,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Grants:  grantNames(env),
	}
	if env.Store != nil {
		names, err := env.Store.List()
		if err != nil {
			return OverviewOut{}, Err(CodeUnavailable, "the profile store could not be read")
		}
		out.ProfileCount = len(names)
	}
	sel, e := readSelection(env)
	if e != nil {
		return OverviewOut{}, e
	}
	out.Selected = sel
	return out, nil
}

// grantNames lists the grants that are on, sorted (never nil).
func grantNames(env Env) []string {
	out := []string{}
	for name, on := range env.Grants {
		if on {
			out = append(out, Escape(name, 64))
		}
	}
	sort.Strings(out)
	return out
}
