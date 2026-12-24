import { describe, expect, it } from 'vitest'
import { attachNotice, detachNotice, machineSnapshot, nextLastCode, nextRefusal, refusalCode, sourceView } from './sourceView'
import type { SourceViewInput } from './sourceView'
import type { AttachSourceResponse } from '../../api/types'

const current = { envmgrVersion: '1.0.0-beta.12', os: 'linux', arch: 'amd64', hostname: 'laptop' }
const old = { ...current, envmgrVersion: '1.0.0-beta.11' }

function input(over: Partial<SourceViewInput> & { machine?: SourceViewInput['machine'] } = {}): SourceViewInput {
  return {
    machine: { online: true, role: 'rw', caps: ['inventory', 'config'], system: current },
    locked: false,
    lastCode: null,
    ...over,
  }
}

function banner(over: Partial<SourceViewInput>) {
  return sourceView(input(over)).banner
}

describe('sourceView', () => {
  it('offers the actions to an online rw machine holding config', () => {
    expect(sourceView(input())).toEqual({ banner: null, actions: true, versionSupport: 'supported' })
  })

  it('offers nothing when the machine could not be read', () => {
    expect(sourceView(input({ machine: null }))).toMatchObject({ banner: 'machineUnknown', actions: false })
  })

  it('takes the first banner in the order offline, update, not allowed, read-only, locked', () => {
    const all = { online: false, role: 'ro', caps: [], system: old }
    expect(banner({ machine: all, locked: true })).toBe('offline')
    expect(banner({ machine: { ...all, online: true }, locked: true })).toBe('update')
    expect(banner({ machine: { ...all, online: true, system: current }, locked: true })).toBe('notAllowed')
    expect(banner({ machine: { ...all, online: true, system: current, caps: ['config'] }, locked: true })).toBe('readOnly')
    expect(banner({ machine: { ...all, online: true, system: current, caps: ['config'], role: 'rw' }, locked: true })).toBe('locked')
  })

  it('says update, never the allow command, for a machine below the minimum or of unknown version without config', () => {
    expect(banner({ machine: { online: true, role: 'rw', caps: [], system: old } })).toBe('update')
    expect(banner({ machine: { online: true, role: 'rw', caps: [], system: null } })).toBe('update')
    expect(banner({ machine: { online: true, role: 'rw', caps: [], system: { ...current, envmgrVersion: 'banana' } } })).toBe('update')
    expect(banner({ machine: { online: true, role: 'rw', caps: [], system: current } })).toBe('notAllowed')
    expect(banner({ machine: { online: true, role: 'rw', caps: null, system: current } })).toBe('notAllowed')
  })

  it('reads the version given before the machine list', () => {
    const machine = { online: true, role: 'rw', caps: [], system: current }
    expect(banner({ machine, version: '1.0.0-beta.11' })).toBe('update')
    expect(banner({ machine: { ...machine, system: old }, version: '1.0.0-beta.15' })).toBe('notAllowed')
  })

  it('does not lock a machine holding config for an old version in a stale inventory', () => {
    expect(banner({ machine: { online: true, role: 'rw', caps: ['config'], system: old } })).toBeNull()
  })

  it('keeps the banner of the last lasting refusal', () => {
    expect(banner({ lastCode: 'unknown_operation' })).toBe('update')
    expect(banner({ lastCode: 'not_granted' })).toBe('notAllowed')
    expect(banner({ lastCode: 'not_granted', machine: { online: true, role: 'rw', caps: ['config'], system: old } })).toBe('update')
    expect(banner({ lastCode: 'read_only' })).toBe('readOnly')
    expect(banner({ lastCode: 'secret_profile' })).toBe('locked')
    expect(banner({ lastCode: 'busy' })).toBeNull()
  })
})

describe('nextLastCode', () => {
  it('forgets after a success, keeps lasting refusals, ignores passing ones', () => {
    expect(nextLastCode('not_granted', undefined)).toBeNull()
    expect(nextLastCode(null, 'not_granted')).toBe('not_granted')
    expect(nextLastCode(null, 'unknown_operation')).toBe('unknown_operation')
    expect(nextLastCode('read_only', 'busy')).toBe('read_only')
    expect(nextLastCode('read_only', null)).toBe('read_only')
    expect(nextLastCode(null, 'offline')).toBeNull()
  })
})

describe('machineSnapshot and refusals', () => {
  const snap = (over: Partial<SourceViewInput> = {}) => machineSnapshot(input(over))

  it('changes with the grants, the role, the version and the reference flag, not the grant order', () => {
    const base = snap()
    expect(snap({ machine: { online: true, role: 'rw', caps: ['config', 'inventory'], system: current } })).toBe(base)
    expect(snap({ machine: { online: false, role: 'rw', caps: ['inventory', 'config'], system: current } })).toBe(base)
    expect(snap({ machine: { online: true, role: 'rw', caps: ['inventory'], system: current } })).not.toBe(base)
    expect(snap({ machine: { online: true, role: 'ro', caps: ['inventory', 'config'], system: current } })).not.toBe(base)
    expect(snap({ machine: { online: true, role: 'rw', caps: ['inventory', 'config'], system: old } })).not.toBe(base)
    expect(snap({ version: '1.0.0-beta.15' })).not.toBe(base)
    expect(snap({ locked: true })).not.toBe(base)
  })

  it('counts a refusal only in the state it was answered in', () => {
    const base = snap()
    const refusal = nextRefusal(null, 'not_granted', base)
    expect(refusalCode(refusal, base)).toBe('not_granted')
    expect(refusalCode(refusal, snap({ version: '1.0.0-beta.15' }))).toBeNull()
    expect(nextRefusal(refusal, 'busy', base)).toEqual(refusal)
    expect(nextRefusal(refusal, 'busy', snap({ locked: true }))).toBeNull()
    expect(nextRefusal(refusal, undefined, base)).toBeNull()
  })
})

describe('notices', () => {
  const answer = (over: Partial<AttachSourceResponse>, setBy: 'parent' | 'local' = 'parent'): AttachSourceResponse => ({
    changed: true,
    keyState: 'missing',
    needsAccept: true,
    source: { type: 'config-server', server: 'https://config.example.com', app: 'billing', env: 'dev', setBy },
    ...over,
  })

  it('says what an attach did, the key and the acceptance step, without the server in a command', () => {
    const lines = attachNotice('dev', 'laptop', answer({}))
    expect(lines).toEqual([
      'The config-server source of dev on laptop is now billing/dev.',
      'The machine holds no key this source may use: on the machine, after checking that you trust this server, run `envmgr config login --profile dev`.',
      'It fetches nothing until someone at the machine runs `envmgr config accept dev`.',
      'The page shows the change once the machine sends its next inventory.',
    ])
    expect(lines.join(' ')).not.toContain('https://')
  })

  it('says an equal source changed nothing, and a local one stays the machine\'s', () => {
    expect(attachNotice('dev', 'laptop', answer({ changed: false, keyState: 'stored', needsAccept: false }))).toEqual([
      'dev on laptop already had this config-server source; nothing changed.',
      'The machine holds a key for exactly this app/env.',
    ])
    expect(attachNotice('dev', 'laptop', answer({ changed: false, needsAccept: false }, 'local'))).toEqual([
      'dev on laptop already uses this source, set on the machine itself; it stays the machine\'s.',
    ])
  })

  it('says what a detach did', () => {
    expect(detachNotice('dev', 'laptop', { changed: true })[0]).toBe(
      'The config-server source of dev on laptop was removed; its local overrides stay.',
    )
    expect(detachNotice('dev', 'laptop', { changed: false })).toEqual(['dev on laptop had no config-server source; nothing changed.'])
  })
})
