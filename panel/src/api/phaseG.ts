// Phase G: config-server sources of a machine's profiles (attach and detach,
// design note section 4.10) and the shared lists of their wire values. The
// C0 contracts come first; the calls (work package wp-panel) follow them.
//
// Nothing a parent does here carries an API key or fetches anything: the
// machine uses an attached source only after someone there accepts the
// profile and stores a key for exactly that server, app and env.

import type { ConfigKeyState, ConfigSetBy } from './types'

// MIN_CONFIG_VERSION is the first envmgr release that contains phase G: a
// machine reporting an older envmgrVersion cannot run `envmgr agent allow
// config`, so the panel tells its user to update envmgr instead. It is the
// tag after phase F's 1.0.0-beta.11 and provisional: the release step corrects
// it when phase G ships under another tag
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
// TOTP re-check). The hub normalizes server and checks the attach rule.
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
