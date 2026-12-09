package dotfiles

import (
	"context"
	"errors"
)

// RepoState is the state of a repository's git work tree as one read-only
// `git status --porcelain=v2 --branch --untracked-files=no` reports it (admin
// panel phase E, section 3 of the design note). It is used by the remote
// status, the remote pull's guards, the inventory detail and the local
// `envmgr dotfiles status`. It carries no remote URL and no path.
type RepoState struct {
	Git      bool   // the folder is a git work tree
	Branch   string // "# branch.head" ("(detached)" when HEAD is detached)
	Head     string // the first 12 hex digits of "# branch.oid"; "" for "(initial)"
	Upstream string // "# branch.upstream" ("origin/main"); "" when there is none or it looks like a URL
	// Ahead and Behind compare with the remote-tracking branch as of the last
	// fetch ("# branch.ab +A -B"); no fetch runs.
	Ahead  int
	Behind int
	Dirty  int // changed tracked entries
}

// errRepoStateNotImplemented answers RepoState until it is built (phase E,
// E-1).
var errRepoStateNotImplemented = errors.New("dotfiles: the repository state is not implemented in this build")

// RepoState reads the state of the repository (dir, else the registered one)
// with exactly one git call with a fixed argument list, the hardening
// command-line overrides and GIT_OPTIONAL_LOCKS=0, so it takes no index lock
// and never rewrites the index. No ref or other text read from the
// repository is passed to git. It needs git 2.11 or newer (porcelain v2).
//
// Stub (phase E contracts): it runs nothing and returns an error.
func (s Service) RepoState(ctx context.Context, dir string, opt GitOptions) (RepoState, error) {
	return RepoState{}, errRepoStateNotImplemented
}
