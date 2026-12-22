// One fetch helper for every panel API module (client.ts, phasec.ts,
// phaseD.ts, phaseE.ts): same-origin JSON, the CSRF double-submit header on
// state-changing methods, the hub's {"error": "..."} body surfaced as the
// thrown message (with its "code" and the parsed body when there are any),
// and one rule for 401 answers.

import { SETUP_REQUIRED_CODE, SETUP_REQUIRED_EVENT } from './session'

export const LOGIN_PATH = '/api/v1/login'

// The hub answers a failed TOTP re-check (reveal, hosts apply and unapply,
// grant removal, token create) with exactly this text: 401 while the session
// stays valid, 429 while the re-check is locked out for a while.
export const TOTP_FAILURE_MESSAGE = 'invalid TOTP code'

// ApiError carries the HTTP status next to the hub's message, so a caller can
// tell a 409 or a 429 from other failures without parsing text. Answers that
// carry a machine-readable code ({"error": "...", "code": "..."}, phase E)
// keep it in `code`, and the whole parsed JSON error body in `body`: a 409
// plan_changed brings the new plan along in it (decision E24). Both stay
// undefined for an answer without them, and for a lost session.
export class ApiError extends Error {
  readonly status: number
  readonly code?: string
  readonly body?: unknown

  constructor(status: number, message: string, code?: string, body?: unknown) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.body = body
  }
}

export interface RequestOptions {
  method?: string
  body?: unknown
  signal?: AbortSignal
}

function getCsrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)envmgr_csrf=([^;]*)/)
  return match ? decodeURIComponent(match[1]) : ''
}

function buildHeaders(method: string): Record<string, string> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (method !== 'GET' && method !== 'HEAD') {
    const token = getCsrfToken()
    if (token) {
      headers['X-CSRF-Token'] = token
    }
  }
  return headers
}

interface ErrorDetails {
  message: string
  code?: string
  body?: unknown
}

// errorDetails reads the hub's {"error": "...", "code": "..."} body. The
// message falls back to the status text for anything else (an empty body, an
// HTML page from a proxy); code is set only for a non-empty string, and body
// only for a JSON object.
async function errorDetails(response: Response): Promise<ErrorDetails> {
  const parsed: unknown = await response.json().catch(() => null)
  const body = parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed)
    ? (parsed as Record<string, unknown>)
    : undefined
  const message = body && typeof body.error === 'string' && body.error !== ''
    ? body.error
    : response.statusText || `HTTP ${response.status}`
  const code = body && typeof body.code === 'string' && body.code !== '' ? body.code : undefined
  return { message, code, body }
}

// isSessionLoss decides what a 401 means (decision D20). The login call
// answers 401 for wrong credentials, and a TOTP re-check answers 401 for a
// wrong or already used code while the session is still valid: both are
// errors the caller shows. Any other 401 means the session is gone.
function isSessionLoss(path: string, message: string): boolean {
  const pathOnly = path.split('?')[0]
  return pathOnly !== LOGIN_PATH && message !== TOTP_FAILURE_MESSAGE
}

async function handleResponse<T>(response: Response, path: string): Promise<T> {
  if (!response.ok) {
    const { message, code, body } = await errorDetails(response)
    if (response.status === 401 && isSessionLoss(path, message)) {
      window.location.href = '/login'
      throw new ApiError(401, 'Unauthorized')
    }
    // A hub whose admin file was removed answers every API route 503
    // setup_required (phase G): AuthContext hears the event and sends the
    // panel to /setup. The error is still thrown to the caller.
    if (response.status === 503 && code === SETUP_REQUIRED_CODE) {
      window.dispatchEvent(new Event(SETUP_REQUIRED_EVENT))
    }
    throw new ApiError(response.status, message, code, body)
  }
  // 204 (logout) has no body to parse.
  if (response.status === 204) {
    return undefined as T
  }
  return (await response.json()) as T
}

export async function request<T>(path: string, { method = 'GET', body, signal }: RequestOptions = {}): Promise<T> {
  const response = await fetch(path, {
    method,
    headers: buildHeaders(method),
    signal,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })
  return handleResponse<T>(response, path)
}
