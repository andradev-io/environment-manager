// The panel's probe of its own session (GET /api/v1/session), asked once
// when the panel loads so a reload, a new tab or a bookmark keeps a valid
// login instead of asking for a new one (and a new TOTP code).

export const SESSION_PATH = '/api/v1/session'

// SessionResponse is the hub's 200 answer. A missing or ended session is a
// 401 with the usual {"error": "..."} body instead.
export interface SessionResponse {
  authenticated: boolean
  // Phase G (G1): the session's admin username; missing from an older hub.
  username?: string
}

// SessionProbeResult is what the probe found: a valid session, none (401),
// no admin yet (phase G: a 503 with code "setup_required", the first-run
// setup page's turn), or no usable answer at all (network error, any other
// 5xx, anything else).
export type SessionProbeResult = 'authenticated' | 'unauthenticated' | 'setup_required' | 'unreachable'

// SessionProbe is what getSession answers: the result, and the session's
// username when the hub named one (phase G; never for another result).
export interface SessionProbe {
  result: SessionProbeResult
  username?: string
}

// SETUP_REQUIRED_CODE is the code of the hub's 503 while no admin exists
// (phase G, G4): every API route but the setup routes answers it.
export const SETUP_REQUIRED_CODE = 'setup_required'

// SETUP_REQUIRED_EVENT is the window event api/http.ts dispatches when a
// later API call answers 503 setup_required (the admin file was removed
// while the panel was open); AuthContext listens and sends the panel to
// /setup. http.ts has no router, hence the event.
export const SETUP_REQUIRED_EVENT = 'envmgr:setup-required'

// Fixed texts of the session check. The notice never carries the error
// itself.
export const sessionContent = {
  unreachable: 'The parent could not be reached. Check that it is running, then sign in or reload the page.',
} as const
