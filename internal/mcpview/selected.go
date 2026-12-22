package mcpview

import (
	"context"
	"time"

	"github.com/andradev-io/environment-manager/internal/selected"
)

// SelectionView is the machine-wide selection: the profile following shells
// activate and which of its parts are selected. It never holds values.
type SelectionView struct {
	Profile    string `json:"profile" jsonschema:"selected profile name"`
	EnvScope   bool   `json:"envScope" jsonschema:"following shells activate the profile's variables"`
	HostsScope bool   `json:"hostsScope" jsonschema:"the profile's hosts entries are wanted on this machine"`
	UpdatedAt  string `json:"updatedAt,omitempty" jsonschema:"when the selection was written (RFC 3339, UTC)"`
}

// SelectedGetIn is the (empty) input of envmgr_selected_get.
type SelectedGetIn struct{}

// SelectedGetOut is the result of envmgr_selected_get.
type SelectedGetOut struct {
	Selected *SelectionView `json:"selected" jsonschema:"the selection, or null when nothing is selected"`
}

// SelectedGet returns the machine-wide profile selection (envmgr_selected_get).
func SelectedGet(ctx context.Context, env Env, _ SelectedGetIn) (SelectedGetOut, *ToolError) {
	if e := ctxErr(ctx); e != nil {
		return SelectedGetOut{}, e
	}
	sel, e := readSelection(env)
	if e != nil {
		return SelectedGetOut{}, e
	}
	return SelectedGetOut{Selected: sel}, nil
}

// readSelection reads the selection file. No selector or an empty selection
// gives nil; an unreadable file gives an unavailable error.
func readSelection(env Env) (*SelectionView, *ToolError) {
	if env.Selected == nil {
		return nil, nil
	}
	s, err := env.Selected.Get()
	if err != nil {
		return nil, Err(CodeUnavailable, "the selection file could not be read")
	}
	return selectionView(s), nil
}

func selectionView(s selected.Selection) *SelectionView {
	if s.Profile == "" {
		return nil
	}
	v := &SelectionView{Profile: s.Profile, EnvScope: s.Env, HostsScope: s.Hosts}
	if !s.UpdatedAt.IsZero() {
		v.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return v
}
