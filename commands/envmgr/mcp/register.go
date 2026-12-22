package mcp

import (
	ctx "context"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/buildinfo"
	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/andradev-io/environment-manager/internal/mcpview"
)

// registerTools adds every tool, resource and prompt to srv. A tool whose
// grant is off is not added at all (not "added and refusing").
//
// Phase 0 skeleton: only a stub envmgr_overview; the tools phase replaces it
// with the mcpview collectors (.claude/plans/mcp-server.md section 6.2).
func registerTools(srv mcpserver.Server, env mcpview.Env, grants map[string]bool) {
	_ = env
	srv.AddTool(mcpserver.NewTool("envmgr_overview",
		"Version, OS and architecture of this envmgr, and which opt-in grants are on. Never returns values.",
		func(_ ctx.Context, _ overviewIn) (overviewOut, error) {
			return overviewOut{
				Version: buildinfo.Version,
				OS:      runtime.GOOS,
				Arch:    runtime.GOARCH,
				Grants:  grantNames(grants),
			}, nil
		}))
}

type overviewIn struct{}

type overviewOut struct {
	Version string   `json:"version"`
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	Grants  []string `json:"grants"`
}
