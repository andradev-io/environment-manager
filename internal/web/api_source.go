package web

import (
	"net/http"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// Config-server sources in the panel (phase G, G3, section 4.10): attach
// (PUT, session only, TOTP) and detach (DELETE, profiles:write) of a
// profile's config-server source on one machine, relayed as config.attach
// and config.detach.
//
// C0 contract: the routes, their rules in apiRouteRules and the
// configChildRefusal table are fixed; the handler bodies are wp-hub's and
// answer 501 until then.

// registerConfigRest registers the config-server source routes.
func registerConfigRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("PUT /api/v1/machines/{machine}/profiles/{profile}/source", h.attachSource)
	api.HandleFunc("DELETE /api/v1/machines/{machine}/profiles/{profile}/source", h.detachSource)
}

// configNotBuiltText answers the C0 stubs.
const configNotBuiltText = "config-server sources are not available on this hub yet"

// attachSource handles PUT /api/v1/machines/{machine}/profiles/{profile}/source.
func (h *apiHandlers) attachSource(w http.ResponseWriter, r *http.Request) {
	writeJSONError(w, http.StatusNotImplemented, configNotBuiltText)
}

// detachSource handles DELETE /api/v1/machines/{machine}/profiles/{profile}/source.
func (h *apiHandlers) detachSource(w http.ResponseWriter, r *http.Request) {
	writeJSONError(w, http.StatusNotImplemented, configNotBuiltText)
}

// configChildRefusals maps a config.* refusal code, after checkConfigAnswer,
// to its HTTP status (the status contract of section 4.10).
var configChildRefusals = map[string]int{
	remote.CodeNotGranted:       http.StatusForbidden,
	remote.CodeReadOnly:         http.StatusForbidden,
	remote.CodeSecretProfile:    http.StatusConflict,
	remote.CodeSourceLocal:      http.StatusConflict,
	remote.CodeUnknownOperation: http.StatusConflict,
	remote.CodeInvalidRequest:   http.StatusConflict,
	remote.CodeConfigFailed:     http.StatusBadGateway,
	remote.CodeInvalidAnswer:    http.StatusBadGateway,
}

// configChildRefusal classifies a config.* answer with OK false, which has
// already passed remote's checkConfigAnswer: the config counterpart of the
// hosts-only hdlChildRefusal. The answer text and the audit reason are both
// remote.ConfigErrorText of the code, never the child's text; a detach
// answered NotFound is 404 "profile not found"; anything else (which cannot
// pass checkConfigAnswer) is 502 invalid_answer.
func configChildRefusal(res remote.Result) relayOutcome {
	if res.Code == "" && res.NotFound {
		text := remote.ConfigErrorText("not_found")
		return relayOutcome{Code: "not_found", Status: http.StatusNotFound, Message: text, Audit: text}
	}
	status, ok := configChildRefusals[res.Code]
	code := res.Code
	if !ok {
		status, code = http.StatusBadGateway, remote.CodeInvalidAnswer
	}
	text := remote.ConfigErrorText(code)
	return relayOutcome{Code: code, Status: status, Message: text, Audit: text}
}
