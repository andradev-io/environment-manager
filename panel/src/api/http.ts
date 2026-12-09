// One fetch helper for every panel API module (client.ts, phasec.ts,
// phaseD.ts): same-origin JSON, the CSRF double-submit header on
// state-changing methods, the hub's {"error": "..."} body surfaced as the
// thrown message, and one rule for 401 answers.

export const LOGIN_PATH = '/api/v1/login'

// The hub answers a failed TOTP re-check (reveal, hosts apply and unapply,
// grant removal, token create) with exactly this text: 401 while the session
// stays valid, 429 while the re-check is locked out for a while.
export const TOTP_FAILURE_MESSAGE = 'invalid TOTP code'

// ApiError carries the HTTP status next to the hub's message, so a caller can
// tell a 409 or a 429 from other failures without parsing text.
export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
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

// errorMessage reads the hub's {"error": "..."} body; anything else (an
// empty body, an HTML page from a proxy) falls back to the status text.
async function errorMessage(response: Response): Promise<string> {
  const body: unknown = await response.json().catch(() => null)
  if (body !== null && typeof body === 'object' && 'error' in body && typeof body.error === 'string' && body.error !== '') {
    return body.error
  }
  return response.statusText || `HTTP ${response.status}`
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
    const message = await errorMessage(response)
    if (response.status === 401 && isSessionLoss(path, message)) {
      window.location.href = '/login'
      throw new ApiError(401, 'Unauthorized')
    }
    throw new ApiError(response.status, message)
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
