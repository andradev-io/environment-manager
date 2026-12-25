// The first-run setup routes (phase G, G4; design note 15.4). They live
// outside the session and token flow, so this module has its own fetch
// helper instead of http.ts's request(): a 401 here is an answer (a wrong
// setup code, a wrong TOTP code, a setup session that ended), never a lost
// login session, so nothing here changes window.location. Every POST but
// start carries X-CSRF-Token from the envmgr_setup_csrf cookie, never the
// login's envmgr_csrf.

import { ApiError } from './http'
import type {
  SetupAccountRequest,
  SetupCancelResponse,
  SetupCodesResponse,
  SetupFinishRequest,
  SetupFinishResponse,
  SetupStartRequest,
  SetupStartResponse,
  SetupStatusResponse,
  SetupTotpResponse,
  SetupVerifyRequest,
} from './types'

export const SETUP_PATH = '/api/v1/setup'

// SETUP_ERROR_CODES are the codes the setup routes answer with.
export const SETUP_ERROR_CODES = {
  expired: 'setup_expired',
  disabled: 'setup_disabled',
  off: 'setup_off',
  session: 'setup_session',
  stage: 'setup_stage',
  busy: 'setup_busy',
  adminExists: 'admin_exists',
} as const

// SetupApiError is an ApiError that also keeps the Retry-After seconds of
// a 429 (the setup code lock names its wait in minutes).
export class SetupApiError extends ApiError {
  readonly retryAfter?: number

  constructor(status: number, message: string, code?: string, retryAfter?: number) {
    super(status, message, code)
    this.name = 'SetupApiError'
    this.retryAfter = retryAfter
  }
}

function setupCsrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)envmgr_setup_csrf=([^;]*)/)
  return match ? decodeURIComponent(match[1]) : ''
}

function retryAfterSeconds(response: Response): number | undefined {
  const raw = response.headers?.get('Retry-After')
  const seconds = raw ? Number.parseInt(raw, 10) : Number.NaN
  return Number.isFinite(seconds) && seconds >= 0 ? seconds : undefined
}

async function setupError(response: Response): Promise<SetupApiError> {
  const parsed: unknown = await response.json().catch(() => null)
  const body = parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as Record<string, unknown>) : undefined
  const message = typeof body?.error === 'string' && body.error !== '' ? body.error : response.statusText || `HTTP ${response.status}`
  const code = typeof body?.code === 'string' && body.code !== '' ? body.code : undefined
  return new SetupApiError(response.status, message, code, retryAfterSeconds(response))
}

interface SetupRequestOptions {
  method?: 'GET' | 'POST'
  body?: unknown
  // csrf sends X-CSRF-Token from envmgr_setup_csrf (every POST but start).
  csrf?: boolean
}

async function setupRequest<T>(path: string, { method = 'GET', body, csrf = false }: SetupRequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (csrf) {
    headers['X-CSRF-Token'] = setupCsrfToken()
  }
  const response = await fetch(path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
    cache: 'no-store',
  })
  if (!response.ok) {
    throw await setupError(response)
  }
  return (await response.json()) as T
}

export function getSetupStatus(): Promise<SetupStatusResponse> {
  return setupRequest<SetupStatusResponse>(SETUP_PATH)
}

export function startSetup(code: string): Promise<SetupStartResponse> {
  const body: SetupStartRequest = { code }
  return setupRequest<SetupStartResponse>(`${SETUP_PATH}/start`, { method: 'POST', body })
}

export function setupAccount(username: string, password: string): Promise<SetupTotpResponse> {
  const body: SetupAccountRequest = { username, password }
  return setupRequest<SetupTotpResponse>(`${SETUP_PATH}/account`, { method: 'POST', body, csrf: true })
}

export function getSetupTotp(): Promise<SetupTotpResponse> {
  return setupRequest<SetupTotpResponse>(`${SETUP_PATH}/totp`)
}

export function verifySetup(totpCode: string): Promise<SetupCodesResponse> {
  const body: SetupVerifyRequest = { totpCode }
  return setupRequest<SetupCodesResponse>(`${SETUP_PATH}/verify`, { method: 'POST', body, csrf: true })
}

export function newSetupCodes(): Promise<SetupCodesResponse> {
  return setupRequest<SetupCodesResponse>(`${SETUP_PATH}/codes`, { method: 'POST', body: {}, csrf: true })
}

export function finishSetup(): Promise<SetupFinishResponse> {
  const body: SetupFinishRequest = { savedRecoveryCodes: true }
  return setupRequest<SetupFinishResponse>(`${SETUP_PATH}/finish`, { method: 'POST', body, csrf: true })
}

export function cancelSetup(): Promise<SetupCancelResponse> {
  return setupRequest<SetupCancelResponse>(`${SETUP_PATH}/cancel`, { method: 'POST', body: {}, csrf: true })
}
