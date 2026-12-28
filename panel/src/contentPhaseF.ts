import { content } from './content'
import { TOTP_FAILURE_MESSAGE } from './api/http'
import { MAX_REQUEST_GROUPS, MAX_REQUEST_NAMES, MIN_PACKAGES_VERSION } from './api/phaseF'
import type {
  PackagesErrorCode,
  PackagesFailure,
  PackagesOutcome,
  PackagesPlanStatus,
  PackagesReason,
  PackagesSelection,
  PackagesState,
} from './api/phaseF'

// Every text of the Packages tab (admin panel phase F). The hub answers
// codes, states and reasons only; the panel explains them with these texts,
// copied from internal/pkgrequest's fixed texts, and never shows text a
// machine wrote.

export const ALLOW_PACKAGES_COMMAND = 'envmgr agent allow packages'

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

// codes: the text of each error code of the package routes (design note
// sections 4 and 6). The Record type makes a missing code a compile error.
const codes: Record<PackagesErrorCode, string> = {
  request_open: 'This machine already has an open package request; wait until it ends or cancel it first.',
  rate_limited: 'Too many package requests in the last 24 hours; try again later.',
  planner_busy: 'The machine is still finishing an earlier plan; try again in a moment.',
  unknown_group: "The machine's package file has no such group.",
  unknown_package: "The machine's built-in catalog has no such package.",
  no_package_file: 'The machine has no package file, so it has no groups to request.',
  file_invalid: "The machine's package file is invalid; `envmgr packages plan` on that machine shows why.",
  needs_review: "The machine's package file is someone else's and needs a review there, so a request cannot use it.",
  plan_too_large: "The machine's plan or package list is over the request limits (500 packages, 1000 steps, 100 groups, 500 catalog names).",
  unknown_request: 'The machine does not have this request.',
  request_final: 'The request has already ended.',
  running: 'The request is being installed on the machine; only the person there can stop it.',
  packages_unavailable: 'Package requests are not available in the agent on that machine.',
  not_granted: `Package requests are not allowed on that machine (run \`${ALLOW_PACKAGES_COMMAND}\` there).`,
  unknown_operation: 'The machine runs an older envmgr without package requests; update envmgr on that machine.',
  read_only: 'This parent is read-only on that machine; package requests need the read-write role.',
  privileged: 'The agent runs as administrator or root; package requests need it to run as the person.',
  drafts_full: 'This machine already has 5 held requests; send or cancel one first.',
  not_held: 'Only a held request can be sent.',
  invalid_answer: 'The machine sent an invalid answer.',
  not_delivered: 'The machine did not take the request in time; nothing was stored there.',
  timeout: 'The machine did not answer in time; the request may have reached it, and its state shows here when it reports.',
  offline: 'The machine is offline.',
  // The hub answers busy both for a dotfiles job in hand and for a full job
  // queue: the text names both.
  busy: 'The machine is busy with a dotfiles change or other jobs; try again in a moment.',
  not_found: 'This parent does not know that machine or request (the machine may have been revoked).',
  hub_unavailable: 'The parent cannot check this request right now; try again later.',
  not_implemented: 'This parent does not serve package requests yet; update envmgr on the parent.',
}

// PackagesCall is the kind of package call that failed: the hub's timeout
// text depends on it (packagesTimeoutText in internal/web/api_packages.go).
export type PackagesCall = 'request' | 'cancel' | 'options'

// timeouts: the timeout text of each call; request is codes.timeout.
const timeouts: Record<PackagesCall, string> = {
  request: codes.timeout,
  cancel: 'The machine did not answer in time; the request may have been cancelled there, and its state shows here when it reports.',
  options: 'The machine did not answer in time.',
}

// notDeliveredCancel: a cancel the machine did not take in time withdrew
// only the cancel job; the request is unchanged there (packagesNotDelivered
// in internal/web/api_packages.go answers the same per op).
const notDeliveredCancel = 'The machine did not take the cancel in time; the request is unchanged there and can still be approved.'

// reasons: why a request ended.
const reasons: Record<PackagesReason, string> = {
  needs_person: 'Some packages need someone at the machine; `envmgr packages install` there shows why.',
  nothing_to_install: 'Nothing to install: every package is already present or skipped.',
  plan_timeout: 'The machine did not finish the plan in time.',
  plan_failed: 'The machine could not make the plan.',
  plan_too_large: codes.plan_too_large,
  plan_interrupted: 'The agent stopped while it made the plan.',
  needs_review: codes.needs_review,
  check_failed: 'Nothing to install, and a package failed its check.',
  install_failed: 'An install failed on the machine.',
  interrupted: 'The install was interrupted on the machine.',
  stopped_unknown: 'The install stopped on the machine without a result (its terminal was closed).',
  by_parent: 'Cancelled from the panel.',
  grant_removed: 'Cancelled: package requests are no longer allowed on the machine.',
  binding_changed: 'Cancelled: the machine was bound to another parent.',
  revoked: 'Cancelled: this parent revoked the machine.',
  left: 'Cancelled: the machine left this parent.',
  token_revoked: 'Cancelled: the API token that drafted it was revoked or expired.',
  not_at_machine: 'Cancelled: the machine does not have this request.',
}

// states: what a request in each state is doing (the hub's fixed texts).
const states: Record<PackagesState, string> = {
  held: 'Held: waiting to be sent from the panel.',
  requested: 'Sent to the machine; waiting for its answer.',
  planning: 'The machine is making the plan.',
  awaiting_approval: 'Waiting for approval at the machine (`envmgr packages pending approve`).',
  running: 'Approved at the machine; installing.',
  finished: 'Finished.',
  failed: 'Failed.',
  rejected: 'Rejected at the machine.',
  expired: 'Expired: nobody approved it within 24 hours.',
  cancelled: 'Cancelled.',
  plan_changed: 'The plan changed on the machine before approval; nothing was run.',
}

// stateLabels: a state in a word or two (list, stepper).
const stateLabels: Record<PackagesState, string> = {
  held: 'Held',
  requested: 'Requested',
  planning: 'Planning',
  awaiting_approval: 'Waiting for approval',
  running: 'Running',
  finished: 'Finished',
  failed: 'Failed',
  rejected: 'Rejected',
  expired: 'Expired',
  cancelled: 'Cancelled',
  plan_changed: 'Plan changed',
}

const planStatuses: Record<PackagesPlanStatus, string> = {
  install: 'Will install',
  present: 'Already present',
  needs_person: 'Needs someone at the machine',
  failed: 'Failed its check',
  skipped: 'Skipped',
}

const outcomes: Record<PackagesOutcome, string> = {
  installed: 'Installed',
  present: 'Already present',
  failed: 'Failed',
  needs_person: 'Needs someone at the machine',
  skipped: 'Skipped',
  not_run: 'Not run',
  interrupted: 'Interrupted',
}

export const contentPhaseF = {
  intro: 'A request names groups of this machine\'s package file or packages of its built-in catalog. The machine makes the plan; nothing is installed until someone there approves it in a terminal.',
  summary: {
    packageFile: 'Package file',
    present: 'present',
    notFound: 'not found',
    unknown: 'unknown (no inventory yet)',
    // The machine's inventory has no packages part: no package file there,
    // or its check failed.
    notReported: 'not reported (no package file there, or its check failed)',
  },
  banners: {
    offline: 'This machine is offline. New requests and sending are off until it connects again.',
    notGranted: 'Package requests are not allowed on this machine. On that machine, run:',
    notGrantedVersionUnknown: 'If that command is missing there, update envmgr on this machine first.',
    update: `Update envmgr on this machine: package requests need envmgr ${MIN_PACKAGES_VERSION} or newer.`,
    updateReported: (version: string) =>
      `Update envmgr on this machine: it reports envmgr ${version}, and package requests need ${MIN_PACKAGES_VERSION} or newer.`,
    updateAnswered: 'Update envmgr on this machine: it answered that it runs an older envmgr without package requests.',
    readOnly: 'This parent is read-only on that machine: package requests need the read-write role. Requests can still be seen and cancelled here.',
    privileged: 'The agent runs as administrator or root; package requests need it to run as the person. On Windows, update envmgr there (newer than 1.0.0-beta.16) and start the agent again. On Linux and macOS, run the agent without sudo.',
    requestOpen: 'A package request is open on this machine; a machine takes one at a time.',
    viewOpen: 'View the open request',
    held: (n: number) => `${plural(n, 'held request is', 'held requests are')} waiting to be sent from this panel.`,
    viewHeld: 'View the newest held request',
  },
  actions: {
    newRequest: 'New request',
  },
  list: {
    title: 'Requests',
    tableLabel: 'Package requests',
    created: 'Created',
    askedFor: 'Asked for',
    state: 'State',
    requestedBy: 'Requested by',
    view: 'View',
    viewLabel: (shortId: string) => `View request ${shortId}`,
    empty: 'No package requests for this machine yet.',
    overdue: 'overdue',
    unconfirmed: 'unconfirmed',
  },
  spec: {
    groups: (names: readonly string[]) => `Groups: ${names.join(', ')}`,
    names: (names: readonly string[]) => `Packages: ${names.join(', ')}`,
    none: '—',
  },
  who: {
    admin: 'the admin (panel)',
    token: (name: string) => `API token ${name}`,
    unknown: '—',
  },
  form: {
    title: (machine: string) => `Ask ${machine} for packages`,
    tabGroups: "Groups from this machine's package file",
    tabCatalog: 'Built-in catalog',
    groupsOff: 'Groups cannot be requested:',
    noFile: 'This machine has no package file, so it has no groups to request.',
    invalidFile: "This machine's package file is invalid; `envmgr packages plan` on that machine shows why.",
    needsReview: "This machine's package file is someone else's and needs a review there, so a request cannot use it.",
    noGroups: "This machine's package file lists no groups.",
    groupLabel: (name: string, items: number) => `${name} (${plural(items, 'package', 'packages')})`,
    catalogInfo: (id: string, revision: number) => `Catalog ${id}, revision ${revision}`,
    filterLabel: 'Filter',
    noNames: "The machine's built-in catalog lists no packages.",
    noMatch: 'No package matches the filter.',
    groupsCount: (n: number) => `${n} of ${MAX_REQUEST_GROUPS} groups selected`,
    namesCount: (n: number) => `${n} of ${MAX_REQUEST_NAMES} packages selected`,
    atLimit: 'That is the most one request can ask for.',
    oneList: "A request asks for groups or for catalog packages, not both: the open tab's choice is sent.",
    asksFor: (selection: PackagesSelection) =>
      selection.kind === 'groups'
        ? `Asks for the groups: ${selection.names.join(', ')}`
        : `Asks for the packages: ${selection.names.join(', ')}`,
    chooseFirst: 'Choose groups or packages first.',
    notice: 'Nothing is installed until someone at the machine approves it there.',
    totpHelper: 'Sending asks for a fresh TOTP code.',
    submit: 'Ask the machine',
    close: 'Close',
    reload: 'Load again',
  },
  detail: {
    title: (shortId: string) => `Request ${shortId}`,
    close: 'Close details',
    loading: content.common.loading,
    askedFor: 'Asked for',
    requestedBy: 'Requested by',
    draftedBy: 'Drafted by',
    created: 'Created',
    lastHeard: 'Last news from the machine',
    approved: 'Approved at the machine',
    yes: 'yes',
    overdue: (since: string) =>
      `No news from the machine since ${since}: this request no longer counts as open here.`,
    unconfirmed: 'Not confirmed: the machine did not answer in time and may have this request; its state shows here when it reports.',
    send: 'Send to the machine',
    sendHelper: 'Sending asks for a fresh TOTP code. Nothing is installed until someone at the machine approves it there.',
    cancel: 'Cancel request',
    cancelRunning: 'A running install can only be stopped by the person at the machine.',
  },
  stepper: {
    label: 'Request progress',
    held: 'Held',
    requested: 'Requested',
    planning: 'Planning',
    awaitingApproval: 'Waiting for approval at the machine',
    running: 'Running',
    final: 'Ended',
  },
  plan: {
    title: 'Plan',
    fullCommands: 'The full command lines are shown on the machine.',
    none: 'No plan yet: the machine sends it here once it has made it.',
    noneFinal: 'The machine reported no plan for this request.',
    tableLabel: 'Plan summary',
    steps: (install: number) => `${plural(install, 'install step', 'install steps')}`,
    sudoValidate: 'sudo asks for a password at the machine',
    refresh: 'the package lists are refreshed first',
    package: 'Package',
    status: 'Status',
    manager: 'Manager',
    packageId: 'Package id',
    elevated: 'Elevated',
    sudo: 'sudo',
    bucket: (bucket: string) => `bucket ${bucket}`,
    noManager: '—',
  },
  result: {
    title: 'Result',
    tableLabel: 'Result summary',
    exitCode: (code: number) => `Exit code ${code}`,
    reboot: 'A restart is needed to finish.',
    newShell: 'Open a new shell on that machine to use what was installed.',
    package: 'Package',
    outcome: 'Outcome',
    manager: 'Manager',
    elevated: 'Elevated',
  },
  // A needs_person item names the way out (decision 36): choco needs an
  // elevated terminal, which a request never uses.
  needsPerson: {
    choco: 'choco needs an elevated terminal, and requests never run elevated: run `envmgr packages install` in an elevated terminal on that machine.',
    other: 'Needs someone at the machine; `envmgr packages install` there shows why.',
  },
  grants: {
    packagesNote: 'Removing the packages grant cancels the held requests and tries to cancel the open request of this machine; an install already running there goes on. The answer says what happened.',
    removed: 'The packages grant was removed.',
    drafts: (n: number) =>
      n === 0 ? 'No held request was waiting.' : `${plural(n, 'held request was', 'held requests were')} cancelled.`,
    // What the hub did with the machine's open request (openRequest).
    openRequest: {
      none: 'No request was open on the machine.',
      cancelled: 'The open request was cancelled on the machine.',
      running: 'An install is running on the machine and goes on; only the person there can stop it.',
      not_reached: 'The machine was not reached: it cancels the open request when it next connects, and until then the request can still be approved there.',
      unknown: "The parent could not read this machine's requests: its Packages tab shows whether one is still open.",
    } as Record<string, string>,
    dismiss: 'Dismiss',
  },
  codes,
  timeouts,
  reasons,
  states,
  stateLabels,
  planStatuses,
  outcomes,
  unknownPackageNamed: (name: string) => `The machine's built-in catalog has no package named ${name}.`,
  // unknownCode answers a failure whose code the panel does not know: its
  // text is never shown, since it may not be the hub's own.
  unknownCode: (code: string) => `The request failed (${code}).`,
  failedStatus: (status: number) => `The request failed (HTTP ${status}).`,
  noAnswer: 'No answer from the parent; check the connection and try again.',
  unknownState: 'Unknown state.',
} as const

function lookup(table: Record<string, string>, key: string): string | undefined {
  return Object.prototype.hasOwnProperty.call(table, key) ? table[key] : undefined
}

const CODE_SHAPE = /^[a-z][a-z_]{0,63}$/

// shownCode is a code, state or status the panel has no text for: shown as
// the identifier it is when it looks like one, never as other text.
function shownCode(code: string): string {
  return CODE_SHAPE.test(code) ? code : contentPhaseF.unknownState
}

export function stateLabel(state: string): string {
  return lookup(stateLabels, state) ?? shownCode(state)
}

// requestMessage is a request's fixed message, as the hub's Message builds
// it: the reason's text when it has one, else the state's (also for a reason
// the panel has no text for).
export function requestMessage(state: string, reason: string | null | undefined): string {
  const byReason = typeof reason === 'string' && reason !== '' ? lookup(reasons, reason) : undefined
  return byReason ?? lookup(states, state) ?? shownCode(state)
}

export function planStatusText(status: string): string {
  return lookup(planStatuses, status) ?? shownCode(status)
}

export function outcomeText(outcome: string): string {
  return lookup(outcomes, outcome) ?? shownCode(outcome)
}

// needsPersonText names the way out for an item that needs someone at the
// machine.
export function needsPersonText(manager: string): string {
  return manager === 'choco' ? contentPhaseF.needsPerson.choco : contentPhaseF.needsPerson.other
}

const TOKEN_REQUESTER = /^token:([A-Za-z0-9][A-Za-z0-9._-]{0,63})$/

// requesterText reads requestedBy or draftedBy: "admin" or "token:<name>"
// (the hub's token name rule); anything else is not shown.
export function requesterText(by: unknown): string {
  if (by === 'admin') {
    return contentPhaseF.who.admin
  }
  const m = typeof by === 'string' ? TOKEN_REQUESTER.exec(by) : null
  return m ? contentPhaseF.who.token(m[1]) : contentPhaseF.who.unknown
}

export function selectionText(selection: PackagesSelection | null): string {
  if (selection === null) {
    return contentPhaseF.spec.none
  }
  return selection.kind === 'groups' ? contentPhaseF.spec.groups(selection.names) : contentPhaseF.spec.names(selection.names)
}

// GrantRemoval is how the panel shows a packages grant removal: its lines
// and whether the open request may still be live at the machine.
export interface GrantRemoval {
  lines: string[]
  warn: boolean
}

// OPEN_REQUEST_SETTLED: the answers after which no request can still be
// approved at the machine for this parent.
const OPEN_REQUEST_SETTLED: ReadonlySet<string> = new Set(['none', 'cancelled'])

// packagesRemovalText explains the hub's answer to a packages grant
// removal with fixed texts: the count of held drafts it cancelled (only a
// whole number is shown) and what happened to the open request. An
// openRequest the panel does not know reads as unknown, never as text.
export function packagesRemovalText(answer: { cancelledDrafts?: unknown; openRequest?: unknown }): GrantRemoval {
  const g = contentPhaseF.grants
  const lines: string[] = [g.removed]
  const n = answer.cancelledDrafts
  if (typeof n === 'number' && Number.isInteger(n) && n >= 0) {
    lines.push(g.drafts(n))
  }
  const open = answer.openRequest
  if (open === undefined || open === null || open === '') {
    return { lines, warn: false }
  }
  const known = typeof open === 'string' ? lookup(g.openRequest, open) : undefined
  lines.push(known ?? g.openRequest.unknown)
  return { lines, warn: known === undefined || !OPEN_REQUEST_SETTLED.has(open as string) }
}

// codeText explains an error code, or undefined when it is not one the
// package routes answer.
export function codeText(code: string): string | undefined {
  return lookup(codes, code)
}

// failureText is the line a failed package call shows:
//   - a failed TOTP re-check (401 "invalid TOTP code", 429 while locked out)
//     gets the panel's TOTP wording, as everywhere else;
//   - a known code gets its text from this file, whatever the message says
//     (unknown_package names the package when the hub named one, and
//     timeout says what call may have reached the machine, and a cancel
//     that was not delivered says the request is unchanged there);
//   - an unknown code gets a generic line naming the code (when it looks
//     like one), never the message: it might carry a machine's own text;
//   - no answer at all gets the panel's own line;
//   - any other answer without a code is the hub's own refusal of the
//     request (validation, session, CSRF, size), so its message is shown.
export function failureText(f: PackagesFailure, call: PackagesCall = 'request'): string {
  if (f.message === TOTP_FAILURE_MESSAGE && (f.status === 401 || f.status === 429)) {
    return f.status === 429 ? content.totp.lockedOut : content.totp.invalid
  }
  if (f.code !== null) {
    if (f.code === 'unknown_package' && f.name !== null) {
      return contentPhaseF.unknownPackageNamed(f.name)
    }
    if (f.code === 'timeout') {
      return timeouts[call]
    }
    if (f.code === 'not_delivered' && call === 'cancel') {
      return notDeliveredCancel
    }
    const known = codeText(f.code)
    if (known !== undefined) {
      return known
    }
    return CODE_SHAPE.test(f.code) ? contentPhaseF.unknownCode(f.code) : contentPhaseF.failedStatus(f.status)
  }
  if (f.status === 0) {
    return contentPhaseF.noAnswer
  }
  return f.message || contentPhaseF.failedStatus(f.status)
}
