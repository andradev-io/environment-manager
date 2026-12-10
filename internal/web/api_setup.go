package web

// eventAdminCreated is the webhook event a successful first-run setup emits
// (phase G, G4, section 15.9): payload keys event, ts, user and ip.
const eventAdminCreated = "admin.created"

// registerSetupRest registers the first-run setup routes of section 15.4 on
// the setup mux (GET /api/v1/setup, POST start, account, verify, codes,
// finish, cancel and GET totp), outside withAuth and apiRouteRules.
//
// C0 contract: the routes and their handlers are wp-setup's; the stub
// registers nothing yet.
func registerSetupRest(rr setupRouteRegistrar, h *apiHandlers) {
	_, _ = rr, h
	_ = setupEvent()
}

// setupEvent names the event a finished setup emits.
func setupEvent() string { return eventAdminCreated }
