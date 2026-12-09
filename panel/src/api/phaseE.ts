// Phase E endpoints: remote dotfiles (status, plan, pull, link, unlink).
// Wire types of POST /api/v1/machines/{machine}/dotfiles/<op> (design note
// section 5). They follow the Go JSON encoding: a field tagged omitempty may
// be missing, and a Go nil slice arrives as null, so readers guard them. The
// hub validates every child answer before it answers, so the enums below are
// closed; a value the panel does not know is still shown as is.

// MIN_DOTFILES_VERSION is the first envmgr release that contains phase E:
// a machine reporting an older envmgrVersion cannot run `envmgr agent allow
// dotfiles`, so the panel tells its user to update envmgr instead. It is the
// next tag after v1.0.0-beta.5; the release step corrects it when phase E
// ships under another tag (.claude/instructions/cut-a-release.md).
export const MIN_DOTFILES_VERSION = '1.0.0-beta.6'

export const DOTFILES_MODES = ['link', 'copy'] as const
export type DotfilesMode = (typeof DOTFILES_MODES)[number]

// Entry states (status, plan): the dotfiles.State enum.
export const DOTFILES_STATES = [
  'ok',
  'copied',
  'missing',
  'wrong-link',
  'conflict',
  'src-missing',
  'skipped',
  'refused',
  'interrupted',
] as const
export type DotfilesState = (typeof DOTFILES_STATES)[number]

// Entry ops (plan, link, unlink): what a link or unlink did or would do.
export const DOTFILES_OPS = [
  'linked',
  'copied',
  'completed',
  'would-linked',
  'would-copied',
  'would-complete',
  'ok',
  'skipped',
  'failed',
  'unlinked',
  'unlinked+restored',
  'unlinked+would-restore',
  'kept',
  'gone',
  'gone+restored',
  'gone+would-restore',
] as const
export type DotfilesOp = (typeof DOTFILES_OPS)[number]

// The ops of a real link or unlink that changed the machine.
export const DOTFILES_CHANGE_OPS: readonly DotfilesOp[] = [
  'linked',
  'copied',
  'completed',
  'unlinked',
  'unlinked+restored',
  'gone',
  'gone+restored',
]

// Why an entry was refused, failed or kept. The panel explains an entry only
// by state, op and reason (contentPhaseE), never by text from the machine.
export const DOTFILES_REASONS = [
  'symlink_not_permitted',
  'changed_since_checked',
  'parent_changed',
  'refused',
  'not_in_repository',
  'not_made_by_envmgr',
  'changed_since_linked',
  'copy_kept',
  'nothing_to_undo',
  'other',
] as const
export type DotfilesReason = (typeof DOTFILES_REASONS)[number]

// Error codes of the dotfiles routes ({"error": "<hub text>", "code": ...}):
// the machine's refusals and the hub's own (offline, busy, not_found,
// timeout, not_delivered, invalid_answer). not_implemented answers a hub
// built before the dotfiles routes were.
export const DOTFILES_ERROR_CODES = [
  'not_granted',
  'read_only',
  'privileged',
  'no_repository',
  'repo_refused',
  'manifest_invalid',
  'plan_changed',
  'plan_too_large',
  'locked',
  'busy',
  'repo_dirty',
  'not_git',
  'no_upstream',
  'git_missing',
  'git_failed',
  'git_timeout',
  'remote_refused',
  'hooks_dir_not_empty',
  'unknown_operation',
  'invalid_answer',
  'not_delivered',
  'timeout',
  'stopped',
  'offline',
  'not_found',
  'not_implemented',
] as const
export type DotfilesErrorCode = (typeof DOTFILES_ERROR_CODES)[number]

// DotfilesRepo is the repository's git state. ahead and behind compare with
// the remote-tracking branch as of the last fetch (no fetch runs): every
// screen labels them "since the last fetch".
export interface DotfilesRepo {
  git: boolean
  branch: string
  // The first 12 hex digits of HEAD; "" before the first commit.
  head: string
  // A name such as "origin/main", never a URL; "" when there is none.
  upstream: string
  ahead: number
  behind: number
  dirty: number
}

// DotfilesEntry is one manifest entry (status, plan, link) or one record
// entry (unlink). It never holds an absolute path except dest, the
// manifest's own text.
export interface DotfilesEntry {
  // Repository-relative source; for unlink "" when outside the repository.
  src?: string
  // The manifest's destination as written; missing for unlink.
  dest?: string
  // "~/..." (or "~\...") when the destination lies inside the home folder.
  target?: string
  // The destination's base name, only when target is missing.
  name?: string
  // One of DotfilesState (status, plan).
  state?: string
  // One of DotfilesOp (plan, link, unlink).
  op?: string
  // A base name only: what would be or was moved aside, or the backup.
  backup?: string
  // One of DotfilesReason, for a refused, failed or kept entry.
  reason?: string
  // The entry's action failed (the cause stays in the machine's log).
  failed?: boolean
  // unlink: how many later backups were left in place.
  newerBackups?: number
}

// Request bodies. No body has any other key: the hub refuses unknown keys.
export type DotfilesStatusRequest = Record<string, never>

export interface DotfilesPlanRequest {
  mode?: DotfilesMode
}

export type DotfilesPullRequest = Record<string, never>

// A real link needs a session and the admin's current TOTP code; tokens
// never reach it.
export interface DotfilesLinkRequest {
  planId: string
  mode?: DotfilesMode
  totpCode: string
}

export interface DotfilesUnlinkRequest {
  dryRun: boolean
}

// Responses (200). The hub computes every count from the validated entries.
export interface DotfilesStatusResponse {
  machine: string
  registered: boolean
  repo?: DotfilesRepo | null
  entries: DotfilesEntry[] | null
  counts: { total: number; inPlace: number; notInPlace: number }
}

// When counts.change is 0 everything is in place and the panel offers no
// link.
export interface DotfilesPlanResponse {
  machine: string
  mode: DotfilesMode
  planId: string
  repo?: DotfilesRepo | null
  entries: DotfilesEntry[] | null
  counts: { change: number; ok: number; skipped: number; refused: number }
}

export interface DotfilesPullResponse {
  machine: string
  repo?: DotfilesRepo | null
  // 12 hex digits each; equal when the repository was already up to date.
  pulled: { from: string; to: string }
  changed: boolean
}

// Entries fail independently: failed entries still answer 200 with
// counts.failed above 0.
export interface DotfilesLinkResponse {
  machine: string
  mode: DotfilesMode
  planId: string
  entries: DotfilesEntry[] | null
  counts: { changed: number; ok: number; skipped: number; failed: number }
}

export interface DotfilesUnlinkResponse {
  machine: string
  dryRun: boolean
  recorded: number
  entries: DotfilesEntry[] | null
  counts: { unlinked: number; restored: number; kept: number; gone: number; failed: number }
}

// The 409 answer of a link whose plan changed: the new plan, in the plan
// response shape, beside the error and its code.
export interface DotfilesPlanChangedBody {
  error: string
  code: 'plan_changed'
  plan: DotfilesPlanResponse
}
