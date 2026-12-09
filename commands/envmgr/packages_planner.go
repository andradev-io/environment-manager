package envmgr

import (
	"github.com/andradev-io/environment-manager/internal/packages/remoteplan"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// The agent plans the package requests of its parent (admin panel phase F)
// with envmgr's own package code. internal/remote must not depend on that
// code (TestRemoteDoesNotDependOnPackages), so it holds the planner in a
// variable that only this file sets. remoteplan's zero Planner plans on this
// machine with the environment of the moment it is asked (a --home given to
// `envmgr agent run` included) and an install engine that only asks the
// package managers read-only questions: it installs nothing. The install
// itself is only ever `envmgr packages pending approve`, run by the person.
func init() {
	remote.PackagesPlanner = remoteplan.New()
}
