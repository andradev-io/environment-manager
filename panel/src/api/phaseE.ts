// Phase E endpoints: remote dotfiles (status, plan, pull, link, unlink).
// Wire types of POST /api/v1/machines/{machine}/dotfiles/<op> (design note
// section 5). They follow the Go JSON encoding: a field tagged omitempty may
// be missing, and a Go nil slice arrives as null, so readers guard them. The
// hub validates every child answer before it answers, so the enums below are
// closed; a value the panel does not know is still shown as is.

import { ApiError, request } from './http'

// MIN_DOTFILES_VERSION is the first envmgr release that contains phase E:
// a machine reporting an older envmgrVersion cannot run `envmgr agent allow
// dotfiles`, so the panel tells its user to update envmgr instead. It is the
// next tag after v1.0.0-beta.10; the release step corrects it when phase E
// ships under another tag (.claude/instructions/cut-a-release.md).
export const MIN_DOTFILES_VERSION = '1.0.0-beta.11'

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
  'needs_approval',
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
// timeout, not_delivered, invalid_answer, and failed: a failure whose code
// the hub does not know, 502). not_implemented answers a hub built before
// the dotfiles routes were.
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
  'failed',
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

// ---------------------------------------------------------------------------
// Versions

// A version as envmgr reports it (buildinfo.Version, "1.0.0-beta.10") or as a
// tag names it ("v1.0.0-beta.10"): v?MAJOR.MINOR.PATCH[-PRERELEASE], SemVer
// 2.0 grammar (no leading zeros in numeric identifiers). Build metadata and
// anything else do not parse.
const IDENT = '(?:0|[1-9]\\d*|\\d*[A-Za-z-][0-9A-Za-z-]*)'
const SEMVER = new RegExp(`^v?(0|[1-9]\\d*)\\.(0|[1-9]\\d*)\\.(0|[1-9]\\d*)(?:-(${IDENT}(?:\\.${IDENT})*))?$`)
const NUMERIC = /^\d+$/

interface ParsedVersion {
  core: [string, string, string]
  pre: string[]
}

// MAX_VERSION_LENGTH bounds the text the pattern ever sees: an inventory's
// envmgrVersion comes from the machine, and a long run of digits would make
// the pattern backtrack for a long time.
const MAX_VERSION_LENGTH = 64

function parseVersion(version: string): ParsedVersion | null {
  if (typeof version !== 'string' || version.length > MAX_VERSION_LENGTH) {
    return null
  }
  const m = SEMVER.exec(version)
  if (!m) {
    return null
  }
  return { core: [m[1], m[2], m[3]], pre: m[4] ? m[4].split('.') : [] }
}

function sign(n: number): number {
  return n < 0 ? -1 : n > 0 ? 1 : 0
}

// compareDigits compares two numeric identifiers. Without leading zeros the
// longer one is larger, and equal lengths compare as text: exact for numbers
// of any size.
function compareDigits(a: string, b: string): number {
  if (a.length !== b.length) {
    return a.length < b.length ? -1 : 1
  }
  return a < b ? -1 : a > b ? 1 : 0
}

// compareIdentifiers is SemVer's rule for one prerelease identifier: numeric
// ones compare as numbers and rank below alphanumeric ones, which compare in
// ASCII order.
function compareIdentifiers(a: string, b: string): number {
  const aNum = NUMERIC.test(a)
  const bNum = NUMERIC.test(b)
  if (aNum && bNum) {
    return compareDigits(a, b)
  }
  if (aNum !== bNum) {
    return aNum ? -1 : 1
  }
  return a < b ? -1 : a > b ? 1 : 0
}

// compareVersions orders two versions by SemVer 2.0 precedence: -1, 0 or 1,
// or null when either does not parse. A prerelease ranks below its release
// (1.0.0-beta.10 < 1.0.0), identifiers compare dot by dot (beta.6 < beta.10),
// and a longer list of equal identifiers ranks higher (beta < beta.1).
export function compareVersions(a: string, b: string): number | null {
  const pa = parseVersion(a)
  const pb = parseVersion(b)
  if (!pa || !pb) {
    return null
  }
  for (let i = 0; i < 3; i++) {
    const c = compareDigits(pa.core[i], pb.core[i])
    if (c !== 0) {
      return c
    }
  }
  if (pa.pre.length === 0 || pb.pre.length === 0) {
    // A release outranks every prerelease of the same version.
    return sign(pb.pre.length - pa.pre.length)
  }
  const n = Math.min(pa.pre.length, pb.pre.length)
  for (let i = 0; i < n; i++) {
    const c = compareIdentifiers(pa.pre[i], pb.pre[i])
    if (c !== 0) {
      return c
    }
  }
  return sign(pa.pre.length - pb.pre.length)
}

// DotfilesVersionSupport says whether a machine's envmgr can take part in
// remote dotfiles: 'too_old' is below MIN_DOTFILES_VERSION (it has no
// `envmgr agent allow dotfiles`), 'unknown' is a version the panel cannot
// read or a machine without an inventory.
export type DotfilesVersionSupport = 'supported' | 'too_old' | 'unknown'

// dotfilesVersionSupport applies the version rule to an inventory's
// envmgrVersion. A development build ("dev", or "" when nothing was stamped:
// buildinfo.IsDev) counts as supported.
export function dotfilesVersionSupport(version: string | null | undefined): DotfilesVersionSupport {
  if (version === undefined || version === null) {
    return 'unknown'
  }
  if (version === '' || version === 'dev') {
    return 'supported'
  }
  const c = compareVersions(version, MIN_DOTFILES_VERSION)
  if (c === null) {
    return 'unknown'
  }
  return c >= 0 ? 'supported' : 'too_old'
}

// ---------------------------------------------------------------------------
// Answers

const PLAN_ID = /^[0-9a-f]{64}$/

// isPlanId reports whether s has the plan id's form: 64 lower-case hex
// digits. The panel treats the id as opaque text; only the machine computes
// it.
export function isPlanId(s: unknown): s is string {
  return typeof s === 'string' && PLAN_ID.test(s)
}

export function isDotfilesMode(s: unknown): s is DotfilesMode {
  return typeof s === 'string' && (DOTFILES_MODES as readonly string[]).includes(s)
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}

// isUsablePlan reports whether a plan answer can back a link: an object with
// a well-formed plan id, a known mode (the one asked for, when given), an
// entry list (or null) and counts. Anything else is refused: the panel never
// offers a link on a plan it cannot read.
export function isUsablePlan(plan: unknown, mode?: DotfilesMode): plan is DotfilesPlanResponse {
  if (!isRecord(plan) || !isPlanId(plan.planId) || !isDotfilesMode(plan.mode)) {
    return false
  }
  if (mode !== undefined && plan.mode !== mode) {
    return false
  }
  if (plan.entries !== null && plan.entries !== undefined && !Array.isArray(plan.entries)) {
    return false
  }
  return isRecord(plan.counts) && typeof plan.counts.change === 'number'
}

// planChangedPlan returns the new plan a 409 plan_changed answer carries, or
// null when err is anything else or the plan in it is not usable.
export function planChangedPlan(err: unknown, mode?: DotfilesMode): DotfilesPlanResponse | null {
  if (!(err instanceof ApiError) || err.status !== 409 || err.code !== 'plan_changed' || !isRecord(err.body)) {
    return null
  }
  const plan = err.body.plan
  return isUsablePlan(plan, mode) ? plan : null
}

// entriesOf reads an answer's entry list: a Go nil slice arrives as null,
// and an omitted one as nothing; an item that is not an object is left out.
export function entriesOf(answer: { entries?: DotfilesEntry[] | null } | null | undefined): DotfilesEntry[] {
  return answer && Array.isArray(answer.entries) ? answer.entries.filter((e) => isRecord(e)) : []
}

// stoppedEntries returns the entries a 504 stopped answer carries under
// "result" (the route's own response shape, holding what the machine did
// before its time ran out), or none when err is anything else or has none.
export function stoppedEntries(err: unknown): DotfilesEntry[] {
  if (!(err instanceof ApiError) || err.status !== 504 || err.code !== 'stopped' || !isRecord(err.body)) {
    return []
  }
  const result = err.body.result
  return isRecord(result) ? entriesOf(result as { entries?: DotfilesEntry[] | null }) : []
}

// dotfilesEntryKeys names each entry by where it points (src, dest, target,
// name) and, for repeats, how many came before it: the same entry keeps its
// key from one plan to the next.
export function dotfilesEntryKeys(entries: readonly DotfilesEntry[]): string[] {
  const seen = new Map<string, number>()
  return entries.map((e) => {
    const id = JSON.stringify([e.src ?? '', e.dest ?? '', e.target ?? '', e.name ?? ''])
    const n = seen.get(id) ?? 0
    seen.set(id, n + 1)
    return `${id}#${n}`
  })
}

// movesAside reports whether an entry moves something aside (has a backup).
function movesAside(e: DotfilesEntry): boolean {
  return typeof e.backup === 'string' && e.backup !== ''
}

// changedDotfilesEntries lists the keys of the entries of after that are new
// or differ from before in what they say: state, op, reason, failed, and
// whether something is moved aside. The backup's name is not compared: it
// holds the time its plan was made ("<name>.envmgr-bak-YYYYMMDD-HHMMSS"), so
// every new plan names it anew, and the plan id itself hashes only whether
// there is a backup, never its name.
export function changedDotfilesEntries(before: readonly DotfilesEntry[], after: readonly DotfilesEntry[]): Set<string> {
  const said = (e: DotfilesEntry) => JSON.stringify([e.state ?? '', e.op ?? '', movesAside(e), e.reason ?? '', e.failed === true])
  const old = new Map<string, string>()
  dotfilesEntryKeys(before).forEach((key, i) => old.set(key, said(before[i])))
  const changed = new Set<string>()
  dotfilesEntryKeys(after).forEach((key, i) => {
    if (old.get(key) !== said(after[i])) {
      changed.add(key)
    }
  })
  return changed
}

// DotfilesFailure is what a failed dotfiles call left: the HTTP status (0
// when there was no answer, or the panel refused to send), the hub's code
// when the answer had one, and the hub's message (shown only for an answer
// without a code; see failureText in contentPhaseE).
export interface DotfilesFailure {
  status: number
  code: string | null
  message: string
}

export function dotfilesFailureOf(err: unknown): DotfilesFailure {
  if (err instanceof ApiError) {
    return { status: err.status, code: err.code ?? null, message: err.message }
  }
  return { status: 0, code: null, message: err instanceof Error ? err.message : String(err) }
}

// ---------------------------------------------------------------------------
// Calls. Every body has exactly the keys below: the hub refuses any other
// key, and no key can name a path, URL, repository, branch or entry.

function dotfilesPath(machine: string, op: string): string {
  return `/api/v1/machines/${encodeURIComponent(machine)}/dotfiles/${op}`
}

const TOTP_CODE = /^\d{6}$/

// isTotpCode reports whether s has a TOTP code's form: exactly 6 digits.
export function isTotpCode(s: unknown): s is string {
  return typeof s === 'string' && TOTP_CODE.test(s)
}

export async function fetchDotfilesStatus(machine: string, signal?: AbortSignal): Promise<DotfilesStatusResponse> {
  const body: DotfilesStatusRequest = {}
  return request<DotfilesStatusResponse>(dotfilesPath(machine, 'status'), { method: 'POST', body, signal })
}

export async function fetchDotfilesPlan(machine: string, mode: DotfilesMode, signal?: AbortSignal): Promise<DotfilesPlanResponse> {
  if (!isDotfilesMode(mode)) {
    throw new Error('invalid mode')
  }
  const body: DotfilesPlanRequest = { mode }
  return request<DotfilesPlanResponse>(dotfilesPath(machine, 'plan'), { method: 'POST', body, signal })
}

export async function pullDotfiles(machine: string, signal?: AbortSignal): Promise<DotfilesPullResponse> {
  const body: DotfilesPullRequest = {}
  return request<DotfilesPullResponse>(dotfilesPath(machine, 'pull'), { method: 'POST', body, signal })
}

// linkDotfiles applies exactly the plan the admin saw (its id) after a TOTP
// re-check. A malformed plan id, mode or code is refused here, before any
// request.
export async function linkDotfiles(machine: string, req: DotfilesLinkRequest, signal?: AbortSignal): Promise<DotfilesLinkResponse> {
  if (!isPlanId(req.planId)) {
    throw new Error('invalid plan id')
  }
  const mode = req.mode ?? 'link'
  if (!isDotfilesMode(mode)) {
    throw new Error('invalid mode')
  }
  if (!isTotpCode(req.totpCode)) {
    throw new Error('a 6-digit TOTP code is required')
  }
  const body: DotfilesLinkRequest = { planId: req.planId, mode, totpCode: req.totpCode }
  return request<DotfilesLinkResponse>(dotfilesPath(machine, 'link'), { method: 'POST', body, signal })
}

// unlinkDotfiles runs a dry run unless dryRun is exactly false.
export async function unlinkDotfiles(machine: string, dryRun: boolean, signal?: AbortSignal): Promise<DotfilesUnlinkResponse> {
  const body: DotfilesUnlinkRequest = { dryRun: dryRun !== false }
  return request<DotfilesUnlinkResponse>(dotfilesPath(machine, 'unlink'), { method: 'POST', body, signal })
}
