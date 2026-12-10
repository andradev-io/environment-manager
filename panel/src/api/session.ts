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

// Fixed texts of the session check. The notice never carries the error
// itself.
export const sessionContent = {
  unreachable: 'The parent could not be reached. Check that it is running, then sign in or reload the page.',
} as const
