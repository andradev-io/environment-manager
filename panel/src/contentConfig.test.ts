import { describe, expect, it } from 'vitest'
import { CONFIG_ERROR_TEXTS, configCommands, configErrorText, configFailureText, contentConfig } from './contentConfig'
import { CONFIG_ERROR_CODES } from './api/phaseG'
import { content } from './content'
import type { InventoryConfig } from './api/types'

// Section 7 of the design note, word for word: the panel copy of the hub's
// fixed texts. A change on either side must change this list.
const SECTION_7: Record<string, string> = {
  not_granted: 'config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)',
  read_only: 'agent was enrolled read-only; mutations are refused',
  secret_profile: 'profile has secret references; the panel cannot change it (manage it on the machine)',
  source_local: "this profile's config-server source was set on the machine; the parent cannot replace it",
  unknown_operation: 'this machine runs an older envmgr; update envmgr on this machine',
  invalid_request: 'the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules',
  config_failed: 'the machine could not change the profile; see the agent log there',
  invalid_answer: 'the machine sent an invalid answer',
  not_found: 'profile not found',
  generic: 'the config-server source change failed on the machine; see the agent log there',
  remote_variable: 'this variable comes from the config server; its value stays on the machine',
  machine_not_found: 'machine not found',
  offline: 'agent is offline',
  busy: 'the machine is busy; try again',
  timeout_applied: 'agent did not answer in time; the change may have been applied',
  timeout: 'agent did not answer in time',
  internal: 'internal error',
}

const BODY_TEXTS = [
  'server, app and env are required',
  'server must be at most 256 characters',
  'server must use only printable ASCII characters (write an international host name in punycode)',
  'server must be an https URL without user info, query or fragment (plain http only for 127.x.x.x or [::1])',
  "server must be https://<host>[:<port>][/<path>] with a lower-case host of letters, digits, '-' and '.', or http://127.x.x.x[:<port>] or http://[::1][:<port>]; a path may hold only letters, digits, '.', '_', '-' and '/'",
  "app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit",
  'the source breaks the attach rules',
]

const UPDATE = 'This machine runs an older envmgr; update envmgr on this machine to attach config-server sources'

describe('fixed texts', () => {
  it('pins the hub texts of section 7', () => {
    expect(CONFIG_ERROR_TEXTS).toEqual(SECTION_7)
  })

  it('pins the body texts in the hub check order', () => {
    const b = contentConfig.body
    expect([b.required, b.tooLong, b.notAscii, b.notHttps, b.grammar, b.segment, b.rules]).toEqual(BODY_TEXTS)
  })

  it('configErrorText answers each child code and the generic text otherwise', () => {
    for (const code of ['not_granted', 'read_only', 'secret_profile', 'source_local', 'unknown_operation', 'invalid_request', 'config_failed', 'invalid_answer', 'not_found']) {
      expect(configErrorText(code)).toBe(SECTION_7[code])
    }
    expect(configErrorText('')).toBe(SECTION_7.generic)
    expect(configErrorText('whatever')).toBe(SECTION_7.generic)
    expect(configErrorText('__proto__')).toBe(SECTION_7.generic)
  })

  it('has a text for every fetch error code', () => {
    for (const code of CONFIG_ERROR_CODES) {
      expect(contentConfig.card.fetchError(code)).not.toBe('an error the panel does not know')
    }
    expect(contentConfig.card.fetchError('unauthorized')).toBe('the config server refused the API key')
    expect(contentConfig.card.fetchError('not_found')).toBe('the app or env does not exist on the config server')
    expect(contentConfig.card.fetchError('unreachable')).toMatch(/^the config server could not be reached/)
    expect(contentConfig.card.fetchError('server_error')).toBe(
      'the config server failed (HTTP 5xx); the machine used its cached copy if it had one',
    )
    expect(contentConfig.card.fetchError('toString')).toBe('an error the panel does not know')
  })
})

describe('configFailureText', () => {
  const f = (status: number, code: string | null, message = 'child text that must not show') => ({ status, code, message })

  it('keeps the dialog on a wrong TOTP code and says when it is locked', () => {
    expect(configFailureText(f(401, null, 'invalid TOTP code'), 'supported')).toBe(content.totp.invalid)
    expect(configFailureText(f(429, null, 'invalid TOTP code'), 'supported')).toBe(content.totp.lockedOut)
  })

  it('shows the fixed text of each code, never the message', () => {
    for (const code of ['read_only', 'secret_profile', 'source_local', 'invalid_request', 'config_failed', 'invalid_answer']) {
      expect(configFailureText(f(409, code), 'supported')).toBe(SECTION_7[code])
    }
    expect(configFailureText(f(403, 'not_granted'), 'supported')).toBe(SECTION_7.not_granted)
    expect(configFailureText(f(409, 'offline'), 'supported')).toBe(SECTION_7.offline)
    expect(configFailureText(f(409, 'busy'), 'supported')).toBe(SECTION_7.busy)
    expect(configFailureText(f(500, 'relay_error'), 'supported')).toBe(SECTION_7.internal)
    expect(configFailureText(f(500, null), 'supported')).toBe(SECTION_7.internal)
    expect(configFailureText(f(502, 'brand_new'), 'supported')).toBe(SECTION_7.generic)
  })

  it('tells the two not_found and timeout texts apart by the hub words only', () => {
    expect(configFailureText(f(404, 'not_found', 'machine not found'), 'supported')).toBe('machine not found')
    expect(configFailureText(f(404, 'not_found', 'profile not found'), 'supported')).toBe('profile not found')
    expect(configFailureText(f(404, 'not_found'), 'supported')).toBe('profile not found')
    expect(configFailureText(f(504, 'timeout', SECTION_7.timeout_applied), 'supported')).toBe(SECTION_7.timeout_applied)
    expect(configFailureText(f(504, 'timeout'), 'supported')).toBe(SECTION_7.timeout)
  })

  it('says to update an older machine on unknown_operation and on not_granted below the minimum', () => {
    expect(configFailureText(f(409, 'unknown_operation'), 'supported')).toBe(UPDATE)
    expect(configFailureText(f(403, 'not_granted'), 'too_old')).toBe(UPDATE)
    expect(configFailureText(f(403, 'not_granted'), 'unknown')).toBe(UPDATE)
  })

  it('shows a known hub 400 text, and nothing it does not know', () => {
    expect(configFailureText(f(400, null, BODY_TEXTS[4]), 'supported')).toBe(BODY_TEXTS[4])
    expect(configFailureText(f(400, null, 'invalid profile name'), 'supported')).toBe('invalid profile name')
    expect(configFailureText(f(403, null), 'supported')).toBe('The config-server source change failed (HTTP 403).')
    expect(configFailureText(f(0, null, 'Failed to fetch'), 'supported')).toBe('Failed to fetch')
  })
})

describe('commands in texts', () => {
  const hostile = "https://a.test$(touch x);id`id`|x"
  const config = (over: Partial<InventoryConfig>): InventoryConfig => ({
    type: 'config-server',
    server: hostile,
    app: 'billing',
    env: 'dev',
    setBy: 'parent',
    keyState: 'missing',
    remoteCount: 0,
    remoteNames: [],
    ...over,
  })

  // Every text the panel prints for a profile, with a hostile server in the
  // source: a command in backticks never holds the server, and only names
  // the profile.
  function everyText(profile: string): string[] {
    const c = contentConfig
    const states: InventoryConfig['keyState'][] = ['stored', 'env', 'missing', 'unknown']
    return [
      ...states.flatMap((keyState) => [
        c.card.keyState(profile, config({ keyState, setBy: 'parent' })),
        c.card.keyState(profile, config({ keyState, setBy: 'local' })),
      ]),
      c.card.needsAccept(profile),
      c.card.serverHidden(profile),
      c.variables.noCache(profile),
      c.notices.keyMissing(profile),
      c.notices.needsAccept(profile),
      c.attach.noFetch,
      ...Object.values(c.banners),
      ...Object.values(CONFIG_ERROR_TEXTS),
    ]
  }

  it('never puts a server inside a command', () => {
    for (const text of everyText('dev')) {
      for (const [, command] of text.matchAll(/`([^`]*)`/g)) {
        expect(command).toMatch(/^envmgr [a-z ]+( --profile)?( [A-Za-z0-9._-]+)?$|^envmgr config (accept|login)$|^\$ENVMGR_CONFIG_API_KEY$/)
        expect(command).not.toContain('://')
      }
    }
  })

  it('names a profile that breaks the profile rule as <profile>', () => {
    expect(configCommands.login('dev')).toBe('envmgr config login --profile dev')
    expect(configCommands.login('x; rm -rf ~')).toBe('envmgr config login --profile <profile>')
    expect(configCommands.accept('$(id)')).toBe('envmgr config accept <profile>')
    expect(configCommands.status('dev')).toBe('envmgr config status dev')
  })

  it('gives each key state its text by who set the source', () => {
    const k = contentConfig.card.keyState
    expect(k('dev', config({ keyState: 'stored', keyScope: 'app' }))).toBe('API key stored on the machine')
    expect(k('dev', config({ keyState: 'stored', keyScope: 'server', setBy: 'local' }))).toBe(
      'API key stored on the machine (server-wide key)',
    )
    expect(k('dev', config({ keyState: 'env', setBy: 'local' }))).toBe('uses $ENVMGR_CONFIG_API_KEY on the machine')
    expect(k('dev', config({ keyState: 'missing', setBy: 'local' }))).toBe(
      'no API key on the machine: run `envmgr config login --profile dev` there',
    )
    expect(k('dev', config({ keyState: 'missing', setBy: 'parent' }))).toBe(
      'no key this source may use: a source set by the parent uses only a key stored for exactly this app/env (never a server-wide key or $ENVMGR_CONFIG_API_KEY); on the machine, after checking that you trust this server, run `envmgr config login --profile dev`',
    )
    expect(k('dev', config({ keyState: 'unknown', setBy: 'local' }))).toBe(
      'not checked on the machine yet: run `envmgr config status dev` there',
    )
  })
})
