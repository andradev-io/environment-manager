import { CONFIG_CAP, configVersionSupport } from '../../api/phaseG'
import type { ConfigVersionSupport, DetachSourceResponse } from '../../api/phaseG'
import type { AttachSourceResponse, Machine } from '../../api/types'
import { contentConfig } from '../../contentConfig'

// What a source card (or the machine page's attach button) shows above its
// actions, and whether it offers them. One banner at a time, first match
// wins (section 4.11); fail closed: when in doubt the card offers nothing.

export type SourceBanner = 'machineUnknown' | 'offline' | 'update' | 'notAllowed' | 'readOnly' | 'locked'

export interface SourceViewInput {
  // The machine as the hub lists it; null when the panel could not read it.
  machine: Pick<Machine, 'online' | 'role' | 'caps' | 'system'> | null
  // The machine's envmgrVersion when the caller knows it better than the
  // machine list (the machine page reads it from the inventory).
  version?: string | null
  // The profile has secret references on that machine.
  locked: boolean
  // The code of the last failed attach or detach there; null after a
  // success or before any.
  lastCode: string | null
}

export interface SourceView {
  banner: SourceBanner | null
  // actions: attach, change and detach may be offered.
  actions: boolean
  versionSupport: ConfigVersionSupport
}

// sourceView decides the banner, in this order:
//  1. the machine could not be read: nothing is offered;
//  2. offline;
//  3. update: the machine answered unknown_operation, or it does not hold
//     the config allowance and its envmgr is older than MIN_CONFIG_VERSION
//     or of unknown version (an older envmgr cannot run `envmgr agent allow
//     config`, so the update text replaces the allow hint; also after a
//     not_granted answer). As in phase E, the version rule applies only
//     without the allowance: a machine that holds it ran that command, so a
//     stale version must not lock it;
//  4. not allowed: the machine does not hold the config allowance, or its
//     last answer was not_granted;
//  5. read-only: the machine's role is anything but "rw", or its last
//     answer was read_only;
//  6. locked: the profile has secret references there.
export function sourceView(input: SourceViewInput): SourceView {
  const machine = input.machine
  const version = input.version !== undefined ? input.version : machine?.system?.envmgrVersion
  const versionSupport = configVersionSupport(version)
  const granted = machine !== null && (machine.caps ?? []).includes(CONFIG_CAP)
  const banner = firstBanner(input, granted, versionSupport)
  return { banner, actions: banner === null, versionSupport }
}

function firstBanner(input: SourceViewInput, granted: boolean, versionSupport: ConfigVersionSupport): SourceBanner | null {
  const machine = input.machine
  if (machine === null) {
    return 'machineUnknown'
  }
  if (!machine.online) {
    return 'offline'
  }
  const allowanceMissing = !granted || input.lastCode === 'not_granted'
  if (input.lastCode === 'unknown_operation' || (allowanceMissing && versionSupport !== 'supported')) {
    return 'update'
  }
  if (allowanceMissing) {
    return 'notAllowed'
  }
  if (machine.role !== 'rw' || input.lastCode === 'read_only') {
    return 'readOnly'
  }
  if (input.locked || input.lastCode === 'secret_profile') {
    return 'locked'
  }
  return null
}

// nextLastCode is the code a card keeps after an attach or detach: none
// after a success; the code of a lasting refusal (the machine's allowance,
// role, version or secret references) after a failure; otherwise the one it
// had (a busy machine or a wrong TOTP code says nothing new about them).
export function nextLastCode(prev: string | null, failureCode: string | null | undefined): string | null {
  if (failureCode === undefined) {
    return null
  }
  switch (failureCode) {
    case 'not_granted':
    case 'read_only':
    case 'unknown_operation':
    case 'secret_profile':
      return failureCode
  }
  return prev
}

// attachNotice is what a successful attach says, from the hub's answer: the
// source as set, whether the machine holds a key for exactly it, and whether
// it waits for `envmgr config accept` there.
export function attachNotice(profile: string, machine: string, answer: AttachSourceResponse): string[] {
  const n = contentConfig.notices
  const source = answer.source
  if (source.setBy === 'local') {
    return [n.attachLocal(profile, machine)]
  }
  const head = answer.changed ? n.attached(profile, machine, source.app, source.env) : n.attachUnchanged(profile, machine)
  const key = answer.keyState === 'stored' ? n.keyStored : n.keyMissing(profile)
  const accept = answer.needsAccept ? [n.needsAccept(profile)] : []
  return [head, key, ...accept, ...(answer.changed ? [n.later] : [])]
}

// detachNotice is what a successful detach says.
export function detachNotice(profile: string, machine: string, answer: DetachSourceResponse): string[] {
  const n = contentConfig.notices
  return answer.changed ? [n.detached(profile, machine), n.later] : [n.detachUnchanged(profile, machine)]
}
