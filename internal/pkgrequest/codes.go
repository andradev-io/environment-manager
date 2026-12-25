package pkgrequest

// The codes of package requests (section 4) and their fixed texts. A machine
// answers a code (remote.Result.Code); the hub, the CLI and (copied) the
// panel show the code's fixed text from ErrorText, never the machine's own
// text (section 10).

// Codes a machine answers to a packages job.
const (
	CodeRequestOpen         = "request_open"         // the machine already has an open request
	CodeRateLimited         = "rate_limited"         // MaxPerDay requests in RateWindow (also the hub's own counts)
	CodePlannerBusy         = "planner_busy"         // the planning slot still holds a goroutine
	CodeUnknownGroup        = "unknown_group"        // the package file has no such group
	CodeUnknownPackage      = "unknown_package"      // the built-in catalog has no such name (Answer.Name)
	CodeNoPackageFile       = "no_package_file"      // groups asked, but the machine has no package file
	CodeFileInvalid         = "file_invalid"         // the package file does not parse
	CodeNeedsReview         = "needs_review"         // someone else's package file (decision 9)
	CodePlanTooLarge        = "plan_too_large"       // a plan or options answer over the limits (never cut)
	CodeUnknownRequest      = "unknown_request"      // cancel: the machine does not have the request
	CodeRequestFinal        = "request_final"        // cancel: the request already ended (Answer.State)
	CodeRunning             = "running"              // cancel: the request is being installed
	CodePackagesUnavailable = "packages_unavailable" // the agent has no planner or request store
)

// The existing remote codes a packages job may answer, with the strings of
// internal/remote (a test there pins them): the grant is missing, the machine
// runs an older envmgr, the binding is read-only, the agent is privileged.
const (
	CodeNotGranted       = "not_granted"
	CodeUnknownOperation = "unknown_operation"
	CodeReadOnly         = "read_only"
	CodePrivileged       = "privileged"
)

// Hub-only codes, never from a machine: a machine has MaxHeldDrafts held
// drafts already, and a send of a request that is not held.
const (
	CodeDraftsFull = "drafts_full"
	CodeNotHeld    = "not_held"
)

// Codes lists every code a machine may answer to a packages job.
var Codes = []string{
	CodeRequestOpen, CodeRateLimited, CodePlannerBusy,
	CodeUnknownGroup, CodeUnknownPackage, CodeNoPackageFile, CodeFileInvalid, CodeNeedsReview, CodePlanTooLarge,
	CodeUnknownRequest, CodeRequestFinal, CodeRunning, CodePackagesUnavailable,
	CodeNotGranted, CodeUnknownOperation, CodeReadOnly, CodePrivileged,
}

// HubOnlyCodes lists the codes only the hub answers.
var HubOnlyCodes = []string{CodeDraftsFull, CodeNotHeld}

// texts holds the fixed text of every code and every reason. A key that is
// both (plan_too_large, needs_review) has one text that fits both.
var texts = map[string]string{
	// codes
	CodeRequestOpen:         "this machine already has an open package request; wait until it ends or cancel it first",
	CodeRateLimited:         "too many package requests in the last 24 hours; try again later",
	CodePlannerBusy:         "the machine is still finishing an earlier plan; try again in a moment",
	CodeUnknownGroup:        "the machine's package file has no such group",
	CodeUnknownPackage:      "the machine's built-in catalog has no such package",
	CodeNoPackageFile:       "the machine has no package file, so it has no groups to request",
	CodeFileInvalid:         "the machine's package file is invalid; `envmgr packages plan` on that machine shows why",
	CodeNeedsReview:         "the machine's package file is someone else's and needs a review there, so a request cannot use it",
	CodePlanTooLarge:        "the machine's plan or package list is over the request limits (500 packages, 1000 steps, 100 groups, 500 catalog names)",
	CodeUnknownRequest:      "the machine does not have this request",
	CodeRequestFinal:        "the request has already ended",
	CodeRunning:             "the request is being installed on the machine; only the person there can stop it",
	CodePackagesUnavailable: "package requests are not available in the agent on that machine",
	CodeNotGranted:          "package requests are not allowed on that machine (run `envmgr agent allow packages` there)",
	CodeUnknownOperation:    "the machine runs an older envmgr without package requests; update envmgr on that machine",
	CodeReadOnly:            "this parent is read-only on that machine; package requests need the read-write role",
	CodePrivileged:          "the agent runs as root, elevated or as a service; package requests need it to run as the person",
	CodeDraftsFull:          "this machine already has 5 held requests; send or cancel one first",
	CodeNotHeld:             "only a held request can be sent",

	// reasons
	ReasonNeedsPerson:      "some packages need someone at the machine; `envmgr packages install` there shows why",
	ReasonNothingToInstall: "nothing to install: every package is already present or skipped",
	ReasonPlanTimeout:      "the machine did not finish the plan in time",
	ReasonPlanFailed:       "the machine could not make the plan",
	ReasonPlanInterrupted:  "the agent stopped while it made the plan",
	ReasonCheckFailed:      "nothing to install, and a package failed its check",
	ReasonInstallFailed:    "an install failed on the machine",
	ReasonInterrupted:      "the install was interrupted on the machine",
	ReasonStoppedUnknown:   "the install stopped on the machine without a result (its terminal was closed)",
	ReasonByParent:         "cancelled from the panel",
	ReasonGrantRemoved:     "cancelled: package requests are no longer allowed on the machine",
	ReasonBindingChanged:   "cancelled: the machine was bound to another parent",
	ReasonRevoked:          "cancelled: this parent revoked the machine",
	ReasonLeft:             "cancelled: the machine left this parent",
	ReasonTokenRevoked:     "cancelled: the API token that drafted it was revoked or expired",
	ReasonNotAtMachine:     "cancelled: the machine does not have this request",
}

// genericText answers a key ErrorText does not know.
const genericText = "the machine refused the package request"

// ErrorText is the fixed text of a code or a reason. Every code and reason of
// this package has one; any other key gets a generic text, so a machine's
// own text is never shown.
func ErrorText(key string) string {
	if t, ok := texts[key]; ok {
		return t
	}
	return genericText
}

// stateTexts holds the fixed text of every state, hub-only ones included.
var stateTexts = map[string]string{
	StateHeld:             "held: waiting to be sent from the panel",
	StateRequested:        "sent to the machine; waiting for its answer",
	StatePlanning:         "the machine is making the plan",
	StateAwaitingApproval: "waiting for approval at the machine (`envmgr packages pending approve`)",
	StateRunning:          "approved at the machine; installing",
	StateFinished:         "finished",
	StateFailed:           "failed",
	StateRejected:         "rejected at the machine",
	StateExpired:          "expired: nobody approved it within 24 hours",
	StateCancelled:        "cancelled",
	StatePlanChanged:      "the plan changed on the machine before approval; nothing was run",
}

// Message is the fixed text of a request in state with reason: the reason's
// text when it has one, else the state's.
func Message(state, reason string) string {
	if reason != "" {
		return ErrorText(reason)
	}
	if t, ok := stateTexts[state]; ok {
		return t
	}
	return "unknown state"
}
