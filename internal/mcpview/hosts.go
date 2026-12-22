package mcpview

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"time"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
)

// Labels of HostsStatusOut.File: which hosts file was read, never its path.
const (
	HostsFileSystem = "system"
	HostsFileCustom = "custom"
)

// HostsStatusIn is the input of envmgr_hosts_status (no arguments).
type HostsStatusIn struct{}

// HostsGroupView is one group of the managed block: its name and how many
// entries it holds, never the entries (no address, no host name).
type HostsGroupView struct {
	Name       string `json:"name" jsonschema:"group name in the envmgr managed block (profile:<name> for an applied profile)"`
	Enabled    bool   `json:"enabled" jsonschema:"false when the group is switched off (its entries are commented out)"`
	EntryCount int    `json:"entryCount" jsonschema:"number of entries in the group"`
}

// HostsStatusOut is the result of envmgr_hosts_status. It holds no entry, no
// line outside the managed block, no diff and no file path.
type HostsStatusOut struct {
	File           string           `json:"file" jsonschema:"system (the OS hosts file) or custom (a file chosen in envmgr's configuration); never a path"`
	Exists         bool             `json:"exists" jsonschema:"the hosts file exists"`
	ManagedBlock   bool             `json:"managedBlock" jsonschema:"the file has an envmgr managed block"`
	Groups         []HostsGroupView `json:"groups" jsonschema:"groups of the managed block, in file order"`
	Truncated      bool             `json:"truncated,omitempty" jsonschema:"more groups exist than are listed"`
	AppliedProfile string           `json:"appliedProfile" jsonschema:"profile whose hosts entries are applied, empty when none"`
	AppliedAt      string           `json:"appliedAt,omitempty" jsonschema:"when that profile was applied (RFC 3339, UTC)"`
}

// HostsStatus reports the managed block of the hosts file and the applied
// profile (envmgr_hosts_status). It only reads: the hosts file (no lock) and
// <home>/hosts-applied.json. A missing hosts file is not an error.
func HostsStatus(ctx context.Context, env Env, in HostsStatusIn) (HostsStatusOut, *ToolError) {
	if e := ctxErr(ctx); e != nil {
		return HostsStatusOut{}, e
	}
	out := HostsStatusOut{File: HostsFileCustom, Groups: []HostsGroupView{}}
	path := env.HostsPath
	if path == "" {
		out.File = HostsFileSystem
		path = hosts.DefaultPath(runtime.GOOS, os.Getenv)
	}

	if env.Home != "" {
		st, err := hostsapply.ReadState(env.Home)
		if err != nil {
			return HostsStatusOut{}, Err(CodeUnavailable, "the record of the applied hosts profile could not be read")
		}
		out.AppliedProfile = st.Profile
		if st.Profile != "" && !st.AppliedAt.IsZero() {
			out.AppliedAt = st.AppliedAt.UTC().Format(time.RFC3339)
		}
	}

	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return HostsStatusOut{}, Err(CodeUnavailable, "the hosts file could not be read")
	}
	out.Exists = true
	if e := ctxErr(ctx); e != nil {
		return HostsStatusOut{}, e
	}
	doc, err := hosts.NewFile(path).Read()
	if err != nil {
		// The error text can quote lines of the file: never returned.
		return HostsStatusOut{}, Err(CodeUnavailable, "the hosts file could not be read or its envmgr managed block is not valid")
	}
	out.ManagedBlock = doc.HasBlock()
	for i, g := range doc.Groups {
		if i >= MaxLimit {
			out.Truncated = true
			break
		}
		out.Groups = append(out.Groups, HostsGroupView{
			Name:       Escape(g.Name, 0), // validated by the parser; escaped anyway
			Enabled:    g.Enabled,
			EntryCount: len(g.Entries),
		})
	}
	return out, nil
}
