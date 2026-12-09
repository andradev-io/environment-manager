import { dotfilesVersionSupport } from '../../api/phaseE'
import type { DotfilesVersionSupport } from '../../api/phaseE'

// What the Dotfiles tab shows above its actions, and which actions it
// offers. One banner at a time; fail closed: when in doubt the tab offers
// less, never more.

export type DotfilesBanner =
  | 'update'
  | 'notGranted'
  | 'offline'
  | 'privileged'
  | 'noRepository'
  | 'repoRefused'
  | 'readOnly'
  | 'busy'
  | 'parentOld'

// none: no action at all (dotfiles control is off); disabled: shown but
// off (the machine is offline); statusOnly: only Check status (to see
// whether the refusal still holds); all: every action.
export type DotfilesActions = 'none' | 'disabled' | 'statusOnly' | 'all'

export interface DotfilesTabInput {
  online: boolean
  role: string
  granted: boolean
  // The inventory's envmgrVersion; undefined without an inventory.
  version: string | undefined
  // From the last status answer, else the inventory; undefined when unknown.
  registered: boolean | undefined
  // The code of the last failed dotfiles call; null after a success.
  lastCode: string | null
}

export interface DotfilesTabView {
  banner: DotfilesBanner | null
  actions: DotfilesActions
  versionSupport: DotfilesVersionSupport
}

// Refusals that hold until something changes on the machine: the tab keeps
// only Check status until a call succeeds again.
const REFUSAL_BANNERS: Readonly<Record<string, DotfilesBanner>> = {
  not_granted: 'notGranted',
  unknown_operation: 'update',
  privileged: 'privileged',
  no_repository: 'noRepository',
  repo_refused: 'repoRefused',
  read_only: 'readOnly',
  not_implemented: 'parentOld',
}

function refusalBanner(code: string | null): DotfilesBanner | undefined {
  if (code === null || !Object.prototype.hasOwnProperty.call(REFUSAL_BANNERS, code)) {
    return undefined
  }
  return REFUSAL_BANNERS[code]
}

// bannerOfCode is the banner a failure with this code gives the tab: a
// lasting refusal's own, busy for busy and locked, offline for offline.
function bannerOfCode(code: string | null): DotfilesBanner | undefined {
  switch (code) {
    case 'busy':
    case 'locked':
      return 'busy'
    case 'offline':
      return 'offline'
  }
  return refusalBanner(code)
}

// failureInBanner reports whether the tab's banner already says what a
// failure with this code says: its alert would only repeat the banner.
export function failureInBanner(view: DotfilesTabView, code: string | null): boolean {
  const banner = bannerOfCode(code)
  return banner !== undefined && banner === view.banner
}

// nextLastCode is the code the tab keeps (lastCode) after a dotfiles call:
// none after a success; a lasting refusal until a call succeeds or another
// lasting refusal replaces it, since a later failure that says nothing about
// it (busy, offline, a timeout, no answer) does not lift it; otherwise the
// code of the new failure.
export function nextLastCode(prev: string | null, next: { ok: true } | { ok: false; code: string | null }): string | null {
  if (next.ok) {
    return null
  }
  if (refusalBanner(prev) !== undefined && refusalBanner(next.code) === undefined) {
    return prev
  }
  return next.code
}

// dotfilesTabView decides the banner and the actions, in this order:
//  1. without the dotfiles grant: no actions, and the allow hint, or "update
//     envmgr" when the machine's envmgr is older than MIN_DOTFILES_VERSION
//     (it has no `envmgr agent allow dotfiles`). The version rule applies
//     here only: a machine holding the grant ran that command, so a stale
//     inventory version must not lock its actions (an older child answers
//     unknown_operation, which gives the update banner below);
//  2. offline: actions shown but disabled;
//  3. a lasting refusal from the machine (privileged, no repository,
//     repository refused, read-only, older envmgr, not granted after all,
//     a parent without the routes): Check status only;
//  4. a read-only machine (the role is anything but "rw"): Check status only;
//  5. no registered repository: Check status only;
//  6. busy or locked: every action, with the try-again banner.
export function dotfilesTabView(input: DotfilesTabInput): DotfilesTabView {
  const versionSupport = dotfilesVersionSupport(input.version)
  if (!input.granted) {
    return { banner: versionSupport === 'too_old' ? 'update' : 'notGranted', actions: 'none', versionSupport }
  }
  if (!input.online) {
    return { banner: 'offline', actions: 'disabled', versionSupport }
  }
  const refusal = refusalBanner(input.lastCode)
  if (refusal !== undefined) {
    return { banner: refusal, actions: 'statusOnly', versionSupport }
  }
  if (input.role !== 'rw') {
    return { banner: 'readOnly', actions: 'statusOnly', versionSupport }
  }
  if (input.registered === false) {
    return { banner: 'noRepository', actions: 'statusOnly', versionSupport }
  }
  if (input.lastCode === 'busy' || input.lastCode === 'locked') {
    return { banner: 'busy', actions: 'all', versionSupport }
  }
  return { banner: null, actions: 'all', versionSupport }
}
