package remote

// configErrorTexts are the fixed texts of the config.* answer codes (phase G,
// section 7). The hub replaces the child's Error with them, so the API, the
// audit log, the webhooks and the hub log never carry a child's text; the
// child answers the same strings.
var configErrorTexts = map[string]string{
	CodeNotGranted:       ErrAgentNoConfig.Error(),
	CodeReadOnly:         ErrAgentReadOnly.Error(),
	CodeSecretProfile:    "profile has secret references; the panel cannot change it (manage it on the machine)",
	CodeSourceLocal:      "this profile's config-server source was set on the machine; the parent cannot replace it",
	CodeUnknownOperation: "this machine runs an older envmgr; update envmgr on this machine",
	CodeInvalidRequest:   "the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules",
	CodeConfigFailed:     "the machine could not change the profile; see the agent log there",
	CodeInvalidAnswer:    "the machine sent an invalid answer",
	configCodeNotFound:   "profile not found",
}

// configCodeNotFound keys the text of a detach answered NotFound (a flag,
// not a child code).
const configCodeNotFound = "not_found"

// configGenericError is the text of "" and of any other code.
const configGenericError = "the config-server source change failed on the machine; see the agent log there"

// ConfigErrorText is the hub's fixed text for a config.* answer code: one
// text per child-answer code of section 7 (not_granted, read_only,
// secret_profile, source_local, unknown_operation, invalid_request,
// config_failed, invalid_answer, not_found), and one generic text for ""
// and any other code.
func ConfigErrorText(code string) string {
	if t, ok := configErrorTexts[code]; ok {
		return t
	}
	return configGenericError
}
