import { content } from './content'
import { TOTP_FAILURE_MESSAGE } from './api/http'
import { MIN_DOTFILES_VERSION } from './api/phaseE'
import type { DotfilesErrorCode, DotfilesFailure, DotfilesReason, DotfilesState } from './api/phaseE'

// Every text of the Dotfiles tab (admin panel phase E). The machine's answers
// carry codes only (states, ops, reasons, error codes); the panel explains
// them with these texts and never shows text the machine wrote.

export const ALLOW_DOTFILES_COMMAND = 'envmgr agent allow dotfiles'

// busy and locked: the hub answers busy while the machine has a dotfiles job
// in hand and while its job queue is full; the machine answers locked while
// another dotfiles change runs there. The code alone cannot tell them apart.
const TRY_AGAIN = 'The machine is busy with another dotfiles change or other jobs; try again.'
const UPDATE_MACHINE = 'Update envmgr on this machine.'
const CHECK_STATUS = 'Time limit hit; part may be done; check status.'

// codes: the text for each error code of the dotfiles routes (design note
// section 9). The Record type makes a missing code a compile error.
const codes: Record<DotfilesErrorCode, string> = {
  not_granted: `Dotfiles control is off for this machine (run \`${ALLOW_DOTFILES_COMMAND}\` on it).`,
  read_only: 'This machine is read-only for this parent.',
  privileged: 'The agent there runs as administrator or root, so dotfiles control is off.',
  no_repository: 'No dotfiles repository is registered there.',
  repo_refused: 'The registered folder breaks a safety rule; register another there.',
  manifest_invalid: "The repository's .dotfiles.config.json is missing or invalid.",
  plan_changed: 'The plan changed; review the new plan.',
  plan_too_large: 'The manifest is too large for remote control; use `envmgr dotfiles` on that machine.',
  locked: TRY_AGAIN,
  busy: TRY_AGAIN,
  repo_dirty: 'Pull refused: the repository has local changes.',
  not_git: 'Pull refused: the folder is not a git repository.',
  no_upstream: 'Pull refused: the branch has no upstream branch.',
  git_missing: 'git is not installed there.',
  git_failed: 'git pull failed; see the agent log on that machine.',
  git_timeout: 'git pull did not finish; see the agent log on that machine.',
  remote_refused: 'A remote of the repository uses a git remote helper; pull it by hand there.',
  hooks_dir_not_empty: "envmgr's empty git hooks folder on that machine is not empty; see the agent log.",
  unknown_operation: UPDATE_MACHINE,
  invalid_answer: 'The machine sent an invalid answer.',
  failed: 'The dotfiles operation failed on the machine; see the agent log on that machine.',
  not_delivered: 'The machine did not take the job in time; nothing was changed.',
  timeout: CHECK_STATUS,
  stopped: CHECK_STATUS,
  offline: 'The machine is offline.',
  not_found: 'The machine is not enrolled with this parent (it may have been revoked).',
  not_implemented: 'This parent does not serve remote dotfiles yet; update envmgr on the parent.',
}

// reasons: why an entry was refused, failed or kept.
const reasons: Record<DotfilesReason, string> = {
  symlink_not_permitted: 'The system refused to make a symbolic link (Windows without Developer Mode); choose Copies as the mode.',
  changed_since_checked: 'It changed between the check and the write; nothing was overwritten.',
  parent_changed: 'A parent folder now leads somewhere else; left alone.',
  refused: 'A safety rule refused the destination or the source.',
  needs_approval: 'A sensitive destination (it can run code or hold credentials). Someone at the machine must approve it with `envmgr dotfiles link`.',
  not_in_repository: 'The source is not in the repository.',
  not_made_by_envmgr: 'What is there was not made by envmgr; left alone.',
  changed_since_linked: 'It is no longer the link or copy envmgr made; left alone.',
  copy_kept: 'A copy is kept: it may have been edited.',
  nothing_to_undo: 'An interrupted link left nothing to undo.',
  other: 'It did not work; the cause is in the agent log on that machine.',
}

// states: an entry's state (status, plan).
const states: Record<DotfilesState, string> = {
  ok: 'Linked',
  copied: 'Copied',
  missing: 'Missing',
  'wrong-link': 'Links elsewhere',
  conflict: 'Something is in the way',
  'src-missing': 'Source missing',
  skipped: 'For another OS',
  refused: 'Refused by a safety rule',
  interrupted: 'Interrupted link',
}

// Ops: what a plan would do, what a link did, what an unlink would do or did.
// A dry-run unlink reports the same ops as a real one ("unlinked" there means
// "would be removed"), so unlink ops have a dry-run text each.
const planOps: Record<string, string> = {
  'would-linked': 'Will link',
  'would-copied': 'Will copy',
  'would-complete': 'Will complete the interrupted link',
  ok: 'Nothing to do',
  skipped: 'Skipped (another OS)',
  failed: 'Refused',
}

const linkOps: Record<string, string> = {
  linked: 'Linked',
  copied: 'Copied',
  completed: 'Completed',
  ok: 'Already in place',
  skipped: 'Skipped (another OS)',
  failed: 'Failed',
}

const unlinkDryOps: Record<string, string> = {
  unlinked: 'Will remove',
  'unlinked+would-restore': 'Will remove and put the backup back',
  kept: 'Will keep',
  gone: 'Already gone; the record entry goes',
  'gone+would-restore': 'Already gone; will put the backup back',
}

const unlinkOps: Record<string, string> = {
  unlinked: 'Removed',
  'unlinked+restored': 'Removed; backup put back',
  kept: 'Kept',
  gone: 'Already gone; record entry dropped',
  'gone+restored': 'Already gone; backup put back',
}

export type DotfilesOpContext = 'plan' | 'link' | 'unlinkDryRun' | 'unlink'

const opsByContext: Record<DotfilesOpContext, Record<string, string>> = {
  plan: planOps,
  link: linkOps,
  unlinkDryRun: unlinkDryOps,
  unlink: unlinkOps,
}

function lookup(table: Record<string, string>, key: string): string | undefined {
  return Object.prototype.hasOwnProperty.call(table, key) ? table[key] : undefined
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

export const contentPhaseE = {
  summary: {
    title: 'Summary',
    registered: 'Registered',
    yes: 'yes',
    no: 'no',
    linksOk: 'Links OK',
    linksBroken: 'Links broken',
    branch: 'Branch',
    upstream: 'Upstream',
    head: 'HEAD',
    behindAhead: 'Behind / ahead since the last fetch',
    behindAheadValue: (behind: number, ahead: number) => `${behind} behind, ${ahead} ahead (since the last fetch)`,
    localChanges: 'Local changes',
    localChangesValue: (n: number) => (n === 0 ? 'none' : plural(n, 'changed tracked file', 'changed tracked files')),
    notInPlace: 'Not in place',
    // The machine did not count the entries (too many, or out of time).
    notCounted: 'not counted',
    noUpstream: '(none)',
    noHead: '(no commit yet)',
    notGit: 'The registered folder is not a git repository.',
    // While the tab still reloads the machine waiting for a newer inventory.
    changedSince: 'Something changed on the machine since this summary; it updates when the machine sends its next inventory.',
    // After the tab's last follow-up reload: it no longer reloads by itself.
    changedSinceStopped:
      'Something changed on the machine since this summary, and no newer inventory has come in yet: reload this page later to see it.',
    noInventory: 'No inventory collected yet: the summary appears after the machine uploads one.',
    notConfigured: 'No dotfiles repository or links recorded in the last inventory.',
  },
  banners: {
    offline: 'This machine is offline. Dotfiles actions are disabled until it connects again.',
    notGranted: 'Dotfiles control is off for this machine. To turn it on, run this on it:',
    notGrantedVersionUnknown: 'If that command is missing there, update envmgr on this machine first.',
    update: `Update envmgr on this machine: remote dotfiles need envmgr ${MIN_DOTFILES_VERSION} or newer.`,
    updateReported: (version: string) =>
      `Update envmgr on this machine: it reports envmgr ${version}, and remote dotfiles need ${MIN_DOTFILES_VERSION} or newer.`,
    noRepository: 'No dotfiles repository is registered there. Register or clone one there with `envmgr dotfiles`.',
    repoRefused: 'The registered folder breaks a safety rule; register another there with `envmgr dotfiles register`.',
    readOnly: 'This machine is read-only for this parent: only Check status is available.',
    privileged: 'The agent there runs as administrator or root, so dotfiles control is off. On Windows, update envmgr there (newer than 1.0.0-beta.16) and start the agent again: hosts editing and dotfiles then work together. On Linux and macOS, run the agent without sudo; hosts editing is off then.',
    busy: TRY_AGAIN,
    parentOld: codes.not_implemented,
  },
  actions: {
    checkStatus: 'Check status',
    pull: 'Pull',
    showPlan: 'Show plan / Link',
    unlink: 'Unlink',
    close: 'Close',
    cancel: 'Cancel',
    pullDirtyHint: 'Pull is off: the repository there has local changes. Commit or discard them on that machine first.',
    pullNotGitHint: 'Pull is off: the registered folder there is not a git repository.',
  },
  status: {
    title: 'Status',
    counts: (total: number, inPlace: number, notInPlace: number) =>
      `${plural(total, 'entry', 'entries')}: ${inPlace} in place, ${notInPlace} not in place`,
    notRegistered: 'No dotfiles repository is registered there.',
    noEntries: 'The manifest lists no entries.',
    changedSince: 'Something changed on the machine since this status: check it again.',
  },
  table: {
    destination: 'Destination',
    source: 'Source',
    state: 'State',
    willHappen: 'What will happen',
    result: 'Result',
    movesAside: 'Moves aside',
    backup: 'Backup',
    reason: 'Why',
    newerBackups: 'Newer backups',
    changedMark: 'Changed',
    failedMark: 'failed',
    none: '—',
  },
  pull: {
    title: (machine: string) => `Pull the dotfiles repository on ${machine}`,
    explain: 'The machine runs git pull --ff-only from its configured upstream branch. Nothing is linked or unlinked.',
    linkedFiles: 'Files linked from this repository on that machine show the pulled content as soon as the pull ends; copies change only at the next link.',
    confirm: 'Pull',
    pulled: (from: string, to: string) => `Pulled: ${from} → ${to}`,
    upToDate: 'Already up to date.',
    showPlan: 'Show plan',
  },
  plan: {
    title: (machine: string) => `Plan and link dotfiles on ${machine}`,
    modeLabel: 'Mode',
    modeLink: 'Symbolic links',
    modeCopy: 'Copies',
    copyHint: 'Windows makes symbolic links only with Developer Mode turned on. Without it, choose Copies: the files are then copied instead of linked.',
    planId: 'Plan id',
    counts: (change: number, ok: number, skipped: number, refused: number) =>
      `${change} to change, ${ok} in place, ${skipped} skipped, ${refused} refused`,
    inPlace: 'Everything is in place: there is nothing to link.',
    totpHelper: 'Linking asks for a fresh TOTP code.',
    link: 'Link',
    reload: 'Show the plan again',
    changed: 'The plan changed; review the new plan. Rows marked Changed differ from the plan you saw.',
    // No listed row differs: what changed is something the rows do not show
    // (a file in the way that was modified, an entry that left the
    // manifest, envmgr's record, the repository's HEAD).
    changedUnlisted:
      'The plan changed; review the new plan. No row differs from the plan you saw: what changed is not listed (for example a file in the way was modified).',
    // Follows changed or changedUnlisted while the new plan has something to
    // link: the code sent was spent.
    newCode: 'Enter a new code to link.',
    stale: 'The plan you saw may no longer be current: show the plan again before linking.',
    linked: (changed: number, ok: number, skipped: number) =>
      `Done: ${changed} changed, ${ok} already in place, ${skipped} skipped.`,
    linkedWithFailures: (changed: number, ok: number, skipped: number, failed: number) =>
      `Done: ${changed} changed, ${ok} already in place, ${skipped} skipped; ${plural(failed, 'entry', 'entries')} failed. The causes are in the agent log on that machine.`,
    // Every entry of the link failed: nothing changed, nothing was in place.
    linkedNothing: (failed: number) =>
      `Nothing was done: ${plural(failed, 'entry', 'entries')} failed. The causes are in the agent log on that machine.`,
  },
  unlink: {
    title: (machine: string) => `Unlink dotfiles on ${machine}`,
    preview: 'This is a dry run: nothing has changed yet. The unlink removes only what envmgr made and still matches its record, and puts backups back.',
    recorded: (n: number) => `${plural(n, 'destination', 'destinations')} recorded.`,
    nothing: 'Nothing to unlink: no destination recorded there would be removed.',
    confirm: 'Unlink',
    stale: 'The unlink may have run in part: run the dry run again before unlinking.',
    reload: 'Show the dry run again',
    done: (unlinked: number, restored: number, kept: number, gone: number) =>
      `Done: ${unlinked} removed, ${restored} backups put back, ${kept} kept, ${gone} already gone.`,
    doneWithFailures: (failed: number) =>
      `${plural(failed, 'entry', 'entries')} failed; the causes are in the agent log on that machine.`,
    copiesKept: 'Copies are kept, since they may have been edited: remove copies on that machine with `envmgr dotfiles unlink --force`.',
  },
  codes,
  reasons,
  states,
  // unknownCode answers a failure whose code the panel does not know: its
  // text is never shown, since it may not be the hub's own.
  unknownCode: (code: string) => `The request failed (${code}).`,
  // Heads the entries a link or unlink that was stopped (504 stopped) did
  // before its time ran out.
  stoppedDone: 'Done before the time limit:',
  failedStatus: (status: number) => `The request failed (HTTP ${status}).`,
  copy: {
    button: 'Copy',
    copied: 'Copied',
    failed: 'Copying failed: select the command and copy it by hand.',
  },
} as const

// stateText explains an entry's state; a state the panel does not know is
// shown as the code it is (the hub accepts only the known ones).
export function stateText(state: string): string {
  return lookup(states, state) ?? state
}

// opText explains an entry's op in its context.
export function opText(op: string, context: DotfilesOpContext): string {
  return lookup(opsByContext[context], op) ?? op
}

// reasonText explains an entry's reason; an unknown one reads as "other".
export function reasonText(reason: string): string {
  return lookup(reasons, reason) ?? reasons.other
}

// codeText explains an error code, or undefined when it is not one the
// dotfiles routes answer.
export function codeText(code: string): string | undefined {
  return lookup(codes, code)
}

const CODE_SHAPE = /^[a-z][a-z_]{0,63}$/

// failureText is the line a failed dotfiles call shows:
//   - a failed TOTP re-check (401 "invalid TOTP code", 429 while locked out)
//     gets the panel's TOTP wording, as everywhere else;
//   - a known code gets its text from this file, whatever the message says;
//   - an unknown code gets a generic line naming the code (when it looks
//     like one), never the message: it might carry a machine's own text;
//   - an answer without a code is the hub's own refusal of the request
//     (validation, session, CSRF, scope, size), so its message is shown.
export function failureText(f: DotfilesFailure): string {
  if (f.message === TOTP_FAILURE_MESSAGE && (f.status === 401 || f.status === 429)) {
    return f.status === 429 ? content.totp.lockedOut : content.totp.invalid
  }
  if (f.code !== null) {
    const known = codeText(f.code)
    if (known !== undefined) {
      return known
    }
    return CODE_SHAPE.test(f.code) ? contentPhaseE.unknownCode(f.code) : contentPhaseE.failedStatus(f.status)
  }
  return f.message || contentPhaseE.failedStatus(f.status)
}
