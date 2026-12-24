// Phase G: config-server sources of a machine's profiles (attach and detach,
// design note section 4.10) and the shared lists of their wire values. The
// C0 contracts come first; the calls (work package wp-panel) follow them.
//
// Nothing a parent does here carries an API key or fetches anything: the
// machine uses an attached source only after someone there accepts the
// profile and stores a key for exactly that server, app and env.

import { ApiError, request } from './http'
import { compareVersions, isTotpCode } from './phaseE'
import type { AttachSourceResponse, ConfigKeyState, ConfigSetBy } from './types'

// MIN_CONFIG_VERSION is the first envmgr release that contains phase G: a
// machine reporting an older envmgrVersion cannot run `envmgr agent allow
// config`, so the panel tells its user to update envmgr instead. It is the
// next tag after v1.0.0-beta.11, as phases E, F and G ship together; the
// release step corrects it when they ship under another tag
// (.claude/instructions/cut-a-release.md).
export const MIN_CONFIG_VERSION = '1.0.0-beta.12'

// CONFIG_CAP is the machine-local allowance the config-server routes need.
export const CONFIG_CAP = 'config'

// CONFIG_KEY_STATES and CONFIG_SET_BY are the closed lists the hub checks.
export const CONFIG_KEY_STATES: readonly ConfigKeyState[] = ['stored', 'env', 'missing', 'unknown']
export const CONFIG_SET_BY: readonly ConfigSetBy[] = ['local', 'parent']

// CONFIG_ERROR_CODES are the fetch error codes a machine reports in
// lastError (configsrc.ErrorCodes, in that order).
export const CONFIG_ERROR_CODES = [
  'no_key',
  'key_store_error',
  'unauthorized',
  'not_found',
  'bad_request',
  'redirect_refused',
  'server_error',
  'unreachable',
  'timeout',
  'invalid_response',
] as const

export type ConfigErrorCode = (typeof CONFIG_ERROR_CODES)[number]

// AttachSourceRequest is the body of PUT
// /api/v1/machines/{machine}/profiles/{profile}/source (session only, with a
// TOTP re-check). The hub checks server as sent against the attach rule,
// which takes only a string already in normalized form.
export interface AttachSourceRequest {
  server: string
  app: string
  env: string
  totpCode: string
}

// DetachSourceResponse is the answer of DELETE
// /api/v1/machines/{machine}/profiles/{profile}/source.
export interface DetachSourceResponse {
  changed: boolean
}

// ---------------------------------------------------------------------------
// Versions

// ConfigVersionSupport says whether a machine's envmgr can hold config-server
// sources from a parent: 'too_old' is below MIN_CONFIG_VERSION (it has no
// `envmgr agent allow config`), 'unknown' is a version the panel cannot read
// or a machine without one.
export type ConfigVersionSupport = 'supported' | 'too_old' | 'unknown'

// configVersionSupport applies the version rule to an envmgrVersion, as
// phase E's dotfilesVersionSupport does: a development build ("dev", or ""
// when nothing was stamped) counts as supported.
export function configVersionSupport(version: string | null | undefined): ConfigVersionSupport {
  if (version === undefined || version === null) {
    return 'unknown'
  }
  if (version === '' || version === 'dev') {
    return 'supported'
  }
  const c = compareVersions(version, MIN_CONFIG_VERSION)
  if (c === null) {
    return 'unknown'
  }
  return c >= 0 ? 'supported' : 'too_old'
}

// ---------------------------------------------------------------------------
// Failures

// ConfigFailure is what a failed attach or detach left: the HTTP status (0
// when there was no answer), the hub's code when the answer had one, and the
// hub's message (contentConfig's configFailureText decides what is shown).
export interface ConfigFailure {
  status: number
  code: string | null
  message: string
}

export function configFailureOf(err: unknown): ConfigFailure {
  if (err instanceof ApiError) {
    return { status: err.status, code: err.code ?? null, message: err.message }
  }
  return { status: 0, code: null, message: err instanceof Error ? err.message : String(err) }
}

// ---------------------------------------------------------------------------
// Calls. The body has exactly the keys of AttachSourceRequest (the hub
// refuses any other key); no field can carry an API key, a header or a value.

function sourcePath(machine: string, profile: string): string {
  return `/api/v1/machines/${encodeURIComponent(machine)}/profiles/${encodeURIComponent(profile)}/source`
}

// attachSource points a profile on one machine at a config-server source
// (session only, after a TOTP re-check; API tokens cannot). The hub checks
// server as sent, without trimming or normalizing it, against every rule
// again; nothing is fetched.
// A code that is not 6 digits is refused here, before any request.
export async function attachSource(
  machine: string,
  profile: string,
  req: AttachSourceRequest,
  signal?: AbortSignal,
): Promise<AttachSourceResponse> {
  if (!isTotpCode(req.totpCode)) {
    throw new Error('a 6-digit TOTP code is required')
  }
  const body: AttachSourceRequest = { server: req.server, app: req.app, env: req.env, totpCode: req.totpCode }
  return request<AttachSourceResponse>(sourcePath(machine, profile), { method: 'PUT', body, signal })
}

// detachSource removes a profile's config-server source on one machine; its
// local variables stay. It sends no body (the hub reads none as {}).
export async function detachSource(machine: string, profile: string, signal?: AbortSignal): Promise<DetachSourceResponse> {
  return request<DetachSourceResponse>(sourcePath(machine, profile), { method: 'DELETE', signal })
}
