import { packagesVersionSupport } from '../../api/phaseF'
import type { PackagesVersionSupport } from '../../api/phaseF'
import type { PackagesAnswerFrom } from '../../hooks/usePhaseF'

// What the Packages tab shows above its requests, and whether it offers a
// new request or the sending of a held one. One banner at a time, the first
// that matches (design note section 9); fail closed: when in doubt the tab
// offers less, never more. Cancelling is decided per request (canCancel).

export type PackagesBanner =
  | 'offline'
  | 'notGranted'
  | 'update'
  | 'readOnly'
  | 'privileged'
  | 'requestOpen'
  | 'held'

export interface PackagesTabInput {
  online: boolean
  role: string
  // The machine record holds the packages grant.
  granted: boolean
  // The inventory's envmgrVersion; undefined without an inventory.
  version: string | undefined
  // The code of the last lasting refusal from the machine (not_granted,
  // unknown_operation, read_only, privileged); null once the machine
  // accepted a call that disproves it (lastCodeAfter).
  lastCode: string | null
  // A request of this machine is open on the hub (not overdue).
  openRequest: boolean
  // How many held requests wait to be sent.
  heldCount: number
  // A list answer arrived: until then the panel cannot tell whether a
  // request is open, so it offers no new one.
  listLoaded: boolean
}

export interface PackagesTabView {
  banner: PackagesBanner | null
  // A new request can be asked for (the form opens).
  canRequest: boolean
  // A held request can be sent.
  canSend: boolean
  versionSupport: PackagesVersionSupport
}

// packagesTabView decides the banner, first match wins:
//  1. offline: nothing reaches the machine;
//  2. not granted (the machine record lacks the grant, or the machine
//     answered not_granted): the allow command, unless the machine's
//     envmgr is older than MIN_PACKAGES_VERSION (it has no such command);
//  3. update: the version is below MIN_PACKAGES_VERSION, or the machine
//     answered unknown_operation;
//  4. read-only binding (the role is anything but "rw", or a read_only
//     answer);
//  5. privileged agent (a privileged answer);
//  6. a request is open: one at a time per machine;
//  7. held requests wait to be sent.
// What the machine record says (offline, no grant, an older envmgr, a role
// other than rw) and an open request offer neither a new request nor
// sending. A refusal the machine answered only shows its banner: the form
// can still ask the machine again (options) once the cause is fixed there,
// and an accepted answer that disproves it clears the banner.
export function packagesTabView(input: PackagesTabInput): PackagesTabView {
  const versionSupport = packagesVersionSupport(input.version)
  const tooOld = versionSupport === 'too_old'
  const recordBlocks = !input.online || !input.granted || tooOld || input.role !== 'rw'
  const allowed = input.listLoaded && !recordBlocks && !input.openRequest
  return {
    banner: firstBanner(input, tooOld),
    canRequest: allowed,
    canSend: allowed,
    versionSupport,
  }
}

function firstBanner(input: PackagesTabInput, tooOld: boolean): PackagesBanner | null {
  if (!input.online) {
    return 'offline'
  }
  if ((!input.granted || input.lastCode === 'not_granted') && !tooOld) {
    return 'notGranted'
  }
  if (tooOld || input.lastCode === 'unknown_operation') {
    return 'update'
  }
  if (input.role !== 'rw' || input.lastCode === 'read_only') {
    return 'readOnly'
  }
  if (input.lastCode === 'privileged') {
    return 'privileged'
  }
  if (input.openRequest) {
    return 'requestOpen'
  }
  return input.heldCount > 0 ? 'held' : null
}

// The lasting refusals an accepted call disproves. The machine answers
// options only with the grant, as the person and with an envmgr that has
// package requests (a read-only binding may still ask for them), and a
// request (a create or a send) only when all of that holds and the role is
// read-write. It cancels a request it has without the grant, from a
// read-only binding and when privileged, so an accepted cancel proves only
// that its envmgr has package requests; the cancel of a held draft is the
// hub's alone and proves nothing about the machine.
const DISPROVED_BY: Readonly<Record<PackagesAnswerFrom, readonly string[]>> = {
  options: ['not_granted', 'unknown_operation', 'privileged'],
  request: ['not_granted', 'unknown_operation', 'privileged', 'read_only'],
  cancel: ['unknown_operation'],
  hub: [],
}

// lastCodeAfter is the lasting refusal the tab still shows after a call
// that was accepted: the same code, unless the answer disproves it.
export function lastCodeAfter(lastCode: string | null, from: PackagesAnswerFrom): string | null {
  return lastCode !== null && DISPROVED_BY[from].includes(lastCode) ? null : lastCode
}

// canCancel says whether a request can be cancelled from the panel: a held
// draft always (the hub alone ends it), a request the machine has only while
// it is online and the request is not running or over.
export function canCancel(state: string, online: boolean): boolean {
  if (state === 'held') {
    return true
  }
  return online && (state === 'requested' || state === 'planning' || state === 'awaiting_approval')
}
