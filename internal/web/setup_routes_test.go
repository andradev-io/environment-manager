package web

import (
	"io"
	"log"
	"slices"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// setupRoutesWant are the eight first-run setup routes of section 15.4.
var setupRoutesWant = []string{
	"GET /api/v1/setup",
	"POST /api/v1/setup/start",
	"POST /api/v1/setup/account",
	"GET /api/v1/setup/totp",
	"POST /api/v1/setup/verify",
	"POST /api/v1/setup/codes",
	"POST /api/v1/setup/finish",
	"POST /api/v1/setup/cancel",
}

// The setup recorder, the package source and the eight routes of section
// 15.4 are one set, and no setup route is in apiRouteRules (no token,
// session or idempotency key reaches one), nor on the API mux.
func TestSetupRouteCoverage(t *testing.T) {
	stack := newWebStack(nil, admin.NewSessionManager(), nil, t.TempDir(), log.New(io.Discard, "", 0))
	recorded := slices.Clone(stack.setupRoutes.patterns)
	source := coreSetupSourceRoutes(t)
	want := slices.Clone(setupRoutesWant)
	slices.Sort(recorded)
	slices.Sort(source)
	slices.Sort(want)
	if !slices.Equal(recorded, want) {
		t.Errorf("the setup recorder holds %v, want %v", recorded, want)
	}
	if !slices.Equal(source, want) {
		t.Errorf("the source registers the setup routes %v, want %v", source, want)
	}
	for _, p := range want {
		if _, ok := apiRouteRules[p]; ok {
			t.Errorf("%s is in apiRouteRules", p)
		}
		if slices.Contains(stack.routes.patterns, p) {
			t.Errorf("%s is registered on the API mux", p)
		}
	}
	for p := range apiRouteRules {
		if coreIsSetupPattern(p) {
			t.Errorf("apiRouteRules holds the setup pattern %s", p)
		}
	}
	for _, p := range stack.routes.patterns {
		if coreIsSetupPattern(p) {
			t.Errorf("the API recorder holds the setup pattern %s", p)
		}
	}
}
