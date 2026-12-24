// Phase F endpoints: package requests (options, create, send, cancel, list,
// get). Wire types of /api/v1/machines/{machine}/packages/... (design note
// section 6) and the shared lists of internal/pkgrequest (sections 3, 4 and
// 8). They follow the Go JSON encoding: a field tagged omitempty may be
// missing, and a Go nil slice arrives as null, so readers guard them. The hub
// validates every machine answer and report before it answers, so the enums
// below are closed; a value the panel does not know is still shown as is.
//
// A request names packages only: groups of the machine's own package file or
// names of its built-in catalog, never a command, a manager, a file, a path
// or a URL. Nothing installs until a person at the machine approves the plan
// in a terminal (`envmgr packages pending approve`). The C0 contracts come
// first; the calls (work package F-8) follow them.

import { ApiError, TOTP_FAILURE_MESSAGE, request } from './http'
import { compareVersions, isTotpCode } from './phaseE'

// MIN_PACKAGES_VERSION is the first envmgr release that contains phase F: a
// machine reporting an older envmgrVersion cannot run `envmgr agent allow
// packages`, so the panel tells its user to update envmgr instead. It is the
// next tag after v1.0.0-beta.11, as phases E, F and G ship together; the
// release step corrects it when they ship under another tag
// (.claude/instructions/cut-a-release.md).
export const MIN_PACKAGES_VERSION = '1.0.0-beta.12'

// The limits of one request (pkgrequest.MaxRequestGroups and
// MaxRequestNames).
export const MAX_REQUEST_GROUPS = 16
export const MAX_REQUEST_NAMES = 32

// Request states: the child states (pkgrequest.States, in their order), then
// the hub-only ones. held is a draft an API token made, waiting to be sent
// from the panel; requested is sent, before the machine's first report.
export const PACKAGES_CHILD_STATES = [
  'planning',
  'awaiting_approval',
  'running',
  'finished',
  'failed',
  'rejected',
  'expired',
  'cancelled',
  'plan_changed',
] as const
export const PACKAGES_HUB_STATES = ['held', 'requested'] as const
export const PACKAGES_STATES = [...PACKAGES_HUB_STATES, ...PACKAGES_CHILD_STATES] as const
export type PackagesState = (typeof PACKAGES_STATES)[number]

// Open on the hub: requested, planning, awaiting_approval and running (one
// per machine). held is not open; every other state is final.
export const PACKAGES_OPEN_STATES: readonly PackagesState[] = ['requested', 'planning', 'awaiting_approval', 'running']
export const PACKAGES_FINAL_STATES: readonly PackagesState[] = [
  'finished',
  'failed',
  'rejected',
  'expired',
  'cancelled',
  'plan_changed',
]

// Why a request ended (pkgrequest.Reasons): one per final record, "" for
// none. token_revoked and not_at_machine are hub-final only.
export const PACKAGES_REASONS = [
  'needs_person',
  'nothing_to_install',
  'plan_timeout',
  'plan_failed',
  'plan_too_large',
  'plan_interrupted',
  'needs_review',
  'check_failed',
  'install_failed',
  'interrupted',
  'stopped_unknown',
  'by_parent',
  'grant_removed',
  'binding_changed',
  'revoked',
  'left',
  'token_revoked',
  'not_at_machine',
] as const
export type PackagesReason = (typeof PACKAGES_REASONS)[number]

// The status of a plan item (pkgrequest.PlanStatuses).
export const PACKAGES_PLAN_STATUSES = ['install', 'present', 'needs_person', 'failed', 'skipped'] as const
export type PackagesPlanStatus = (typeof PACKAGES_PLAN_STATUSES)[number]

// The outcome of a result item after an approved run (pkgrequest.Outcomes).
export const PACKAGES_OUTCOMES = [
  'installed',
  'present',
  'failed',
  'needs_person',
  'skipped',
  'not_run',
  'interrupted',
] as const
export type PackagesOutcome = (typeof PACKAGES_OUTCOMES)[number]

// The package managers a plan or result names (pkgrequest.Managers).
export const PACKAGES_MANAGERS = [
  'apt',
  'dnf',
  'pacman',
  'brew',
  'brew-cask',
  'winget',
  'scoop',
  'choco',
  'nix',
  'flatpak',
] as const
export type PackagesManager = (typeof PACKAGES_MANAGERS)[number]

// Error codes of the package routes ({"error": "<hub text>", "code": ...}):
// the machine's refusals (pkgrequest.Codes), the hub's own (drafts_full,
// not_held, offline, busy, not_found, timeout, not_delivered,
// invalid_answer, and hub_unavailable, a 503 when the hub cannot check the
// request: a file it cannot read). not_implemented answers a hub built
// before the package routes were.
export const PACKAGES_ERROR_CODES = [
  'request_open',
  'rate_limited',
  'planner_busy',
  'unknown_group',
  'unknown_package',
  'no_package_file',
  'file_invalid',
  'needs_review',
  'plan_too_large',
  'unknown_request',
  'request_final',
  'running',
  'packages_unavailable',
  'not_granted',
  'unknown_operation',
  'read_only',
  'privileged',
  'drafts_full',
  'not_held',
  'invalid_answer',
  'not_delivered',
  'timeout',
  'offline',
  'busy',
  'not_found',
  'hub_unavailable',
  'not_implemented',
] as const
export type PackagesErrorCode = (typeof PACKAGES_ERROR_CODES)[number]

// ---------------------------------------------------------------------------
// Wire types

// PackagesSpec is what a request asks for: exactly one of the two lists.
export interface PackagesSpec {
  packageGroups?: string[] | null
  packageNames?: string[] | null
}

// The answer to options: the machine's package file and built-in catalog.
export interface PackagesOptionGroup {
  name: string
  items: number
}

export interface PackagesOptionsFile {
  found: boolean
  invalid: boolean
  // someone else's file: no request can use it until it is reviewed there
  needsReview: boolean
  groups?: PackagesOptionGroup[] | null
}

export interface PackagesOptionsCatalog {
  id: string
  revision: number
  names?: string[] | null
}

export interface PackagesOptionsResponse {
  file: PackagesOptionsFile
  catalog: PackagesOptionsCatalog
}

// The plan summary: never a command line, a note, a path or a URL; the full
// commands are shown only on the machine.
export interface PackagesPlanItem {
  name: string
  status: PackagesPlanStatus
  manager: PackagesManager | ''
  id: string
  bucket: string
  elevated: boolean
  sudo: boolean
}

export interface PackagesPlanSteps {
  install: number
  sudoValidate: boolean
  refresh: boolean
  sudoDrop: boolean
}

export interface PackagesPlan {
  planId: string
  items: PackagesPlanItem[] | null
  steps: PackagesPlanSteps
}

// The result summary after an approved run.
export interface PackagesResultItem {
  name: string
  outcome: PackagesOutcome
  manager: PackagesManager | ''
  elevated: boolean
}

export interface PackagesResult {
  exitCode: number
  reboot: boolean
  newShell: boolean
  items: PackagesResultItem[] | null
}

// PackageRequest is the request object of create, send, list and get. The
// times are the hub's times of the machine's reports, never its clock;
// message is the hub's fixed text for the state and the reason.
export interface PackageRequest {
  id: string
  machine: string
  state: PackagesState
  reason: PackagesReason | ''
  spec: PackagesSpec
  // "admin", or "token:<name>" for a draft a token made and a session sent
  requestedBy: string
  // "token:<name>" for a draft a token made
  draftedBy?: string
  createdAt: string
  updatedAt: string
  lastHeardAt?: string
  // no report for 25 hours: no longer open on the hub
  overdue: boolean
  // the relay timed out after the machine may have stored it
  unconfirmed: boolean
  // a person at the machine approved the plan
  approved: boolean
  plan?: PackagesPlan | null
  result?: PackagesResult | null
  message: string
}

export interface PackagesListResponse {
  requests: PackageRequest[] | null
}

// Request bodies. A session's create and send carry the admin's current TOTP
// code; an API token sends none (its create stores a held draft, and it
// cannot send).
export type PackagesOptionsRequest = Record<string, never>

export interface PackagesCreateRequest {
  packageGroups?: string[]
  packageNames?: string[]
  totpCode?: string
}

export interface PackagesSendRequest {
  totpCode: string
}

export type PackagesCancelRequest = Record<string, never>

// The 409 unknown_package body also names the first requested package the
// machine's built-in catalog lacks.
export interface PackagesUnknownPackageBody {
  error: string
  code: 'unknown_package'
  name?: string
}

// The 200 answer of a cancel: the request with the state it has now (the
// machine's, or the hub-final cancelled of a held draft or of a request the
// machine does not have). Read with isPackageRequest before use.
export type PackagesCancelResponse = Partial<PackageRequest>

// ---------------------------------------------------------------------------
// Versions

// PackagesVersionSupport says whether a machine's envmgr can take part in
// package requests: 'too_old' is below MIN_PACKAGES_VERSION (it has no
// `envmgr agent allow packages`), 'unknown' is a version the panel cannot
// read or a machine without an inventory.
export type PackagesVersionSupport = 'supported' | 'too_old' | 'unknown'

// packagesVersionSupport applies the version rule to an inventory's
// envmgrVersion, as phase E's dotfilesVersionSupport does: a development
// build ("dev", or "" when nothing was stamped) counts as supported.
export function packagesVersionSupport(version: string | null | undefined): PackagesVersionSupport {
  if (version === undefined || version === null) {
    return 'unknown'
  }
  if (version === '' || version === 'dev') {
    return 'supported'
  }
  const c = compareVersions(version, MIN_PACKAGES_VERSION)
  if (c === null) {
    return 'unknown'
  }
  return c >= 0 ? 'supported' : 'too_old'
}

// ---------------------------------------------------------------------------
// Names, ids and selections

const REQUEST_ID = /^[0-9a-f]{32}$/

// isRequestId reports whether s has a request id's form: 32 lower-case hex
// digits, made by the hub. The panel never builds a path from anything else.
export function isRequestId(s: unknown): s is string {
  return typeof s === 'string' && REQUEST_ID.test(s)
}

// pkgid.ValidName: 1 to 64 lower-case ASCII letters, digits, '.', '_' and
// '-', starting and ending with a letter or digit, and no "..". Group names
// and catalog names follow the same rule.
const PACKAGE_NAME = /^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$/

export function isPackageName(s: unknown): s is string {
  return typeof s === 'string' && PACKAGE_NAME.test(s) && !s.includes('..')
}

// PackagesSelection is what the panel asks a machine for: groups of the
// machine's own package file, or names of its built-in catalog, never both,
// and never a command, a manager, a file, a path or a URL.
export type PackagesSelection =
  | { kind: 'groups'; names: readonly string[] }
  | { kind: 'names'; names: readonly string[] }

function isRecord(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}

// isValidSelection applies the request limits the hub and the machine
// enforce (section 4): 1 to 16 groups or 1 to 32 names, each a valid name,
// no repeats.
export function isValidSelection(s: unknown): s is PackagesSelection {
  if (!isRecord(s) || (s.kind !== 'groups' && s.kind !== 'names') || !Array.isArray(s.names)) {
    return false
  }
  const names: unknown[] = s.names
  const max = s.kind === 'groups' ? MAX_REQUEST_GROUPS : MAX_REQUEST_NAMES
  return names.length >= 1 && names.length <= max && names.every(isPackageName) && new Set(names).size === names.length
}

// selectionOf reads a request's spec as a selection, or null when it holds
// neither list.
export function selectionOf(spec: PackagesSpec | null | undefined): PackagesSelection | null {
  if (!isRecord(spec)) {
    return null
  }
  const names = (v: unknown): string[] => (Array.isArray(v) ? v.filter((n): n is string => typeof n === 'string') : [])
  const groups = names(spec.packageGroups)
  if (groups.length > 0) {
    return { kind: 'groups', names: groups }
  }
  const packages = names(spec.packageNames)
  return packages.length > 0 ? { kind: 'names', names: packages } : null
}

// ---------------------------------------------------------------------------
// Idempotency

// newIdempotencyKey makes the Idempotency-Key of one create, send or cancel:
// "panel-" and 32 random hex digits, inside the hub's rule (1 to 255
// printable ASCII characters). The hub stores a 2xx answer under the key for
// 24 hours, so sending the same request again with the same key replays
// that answer instead of acting twice.
export function newIdempotencyKey(): string {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  return `panel-${Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')}`
}

const IDEMPOTENCY_KEY = /^[\x21-\x7e]{1,255}$/

export function isIdempotencyKey(s: unknown): s is string {
  return typeof s === 'string' && IDEMPOTENCY_KEY.test(s)
}

// ---------------------------------------------------------------------------
// Answers

// isPackageRequest reports whether v can be shown as a request: an object
// with a request id and a state. Every other field is read defensively.
export function isPackageRequest(v: unknown): v is PackageRequest {
  return isRecord(v) && isRequestId(v.id) && typeof v.state === 'string'
}

// requestsOf reads a list answer in the hub's order (newest first): a Go nil
// slice arrives as null, an entry that is not a request is left out, and an
// id is listed once.
export function requestsOf(answer: unknown): PackageRequest[] {
  if (!isRecord(answer) || !Array.isArray(answer.requests)) {
    return []
  }
  const seen = new Set<string>()
  const out: PackageRequest[] = []
  for (const r of answer.requests) {
    if (isPackageRequest(r) && !seen.has(r.id)) {
      seen.add(r.id)
      out.push(r)
    }
  }
  return out
}

function recordsOf<T>(v: unknown): T[] {
  return Array.isArray(v) ? (v.filter((i) => isRecord(i) && typeof i.name === 'string') as T[]) : []
}

// planItemsOf and resultItemsOf read a request's plan and result items: an
// item without a name is left out.
export function planItemsOf(r: PackageRequest | null | undefined): PackagesPlanItem[] {
  return r && isRecord(r.plan) ? recordsOf<PackagesPlanItem>(r.plan.items) : []
}

export function resultItemsOf(r: PackageRequest | null | undefined): PackagesResultItem[] {
  return r && isRecord(r.result) ? recordsOf<PackagesResultItem>(r.result.items) : []
}

// isOptionsAnswer reports whether an options answer has its two parts.
export function isOptionsAnswer(v: unknown): v is PackagesOptionsResponse {
  return isRecord(v) && isRecord(v.file) && isRecord(v.catalog)
}

// optionGroupsOf lists the package file's groups that can be asked for: a
// valid name with an item count, each name once.
export function optionGroupsOf(options: PackagesOptionsResponse | null): PackagesOptionGroup[] {
  const groups = options && isRecord(options.file) && Array.isArray(options.file.groups) ? options.file.groups : []
  const seen = new Set<string>()
  return groups.filter((g): g is PackagesOptionGroup => {
    if (!isRecord(g) || !isPackageName(g.name) || typeof g.items !== 'number' || seen.has(g.name)) {
      return false
    }
    seen.add(g.name)
    return true
  })
}

// catalogNamesOf lists the built-in catalog's names that can be asked for.
export function catalogNamesOf(options: PackagesOptionsResponse | null): string[] {
  const names = options && isRecord(options.catalog) && Array.isArray(options.catalog.names) ? options.catalog.names : []
  return [...new Set(names.filter(isPackageName))]
}

// PackagesCatalogInfo is the built-in catalog a machine names in its
// options: its id and revision.
export interface PackagesCatalogInfo {
  id: string
  revision: number
}

// catalogInfoOf reads the built-in catalog's id and revision for display,
// or null: the machine wrote them, so they are shown only in the form a
// catalog has (an id with the catalog name rule of catalog.Build, which is
// pkgid.ValidName, and a revision from 1 that a number holds exactly), never
// as other text.
export function catalogInfoOf(options: PackagesOptionsResponse | null): PackagesCatalogInfo | null {
  const catalog: unknown = options?.catalog
  if (!isRecord(catalog) || !isPackageName(catalog.id)) {
    return null
  }
  const revision = catalog.revision
  return typeof revision === 'number' && Number.isSafeInteger(revision) && revision >= 1
    ? { id: catalog.id, revision }
    : null
}

const OPEN_STATES: readonly string[] = PACKAGES_OPEN_STATES
const FINAL_STATES: readonly string[] = PACKAGES_FINAL_STATES

// isOpenRequest: open on the hub, which allows one per machine: requested
// (unconfirmed included), planning, awaiting_approval or running, and not
// overdue (no news for 25 hours frees the machine on the hub).
export function isOpenRequest(r: PackageRequest): boolean {
  return OPEN_STATES.includes(r.state) && r.overdue !== true
}

export function isFinalState(state: string): boolean {
  return FINAL_STATES.includes(state)
}

// PackagesFailure is what a failed package call left: the HTTP status (0
// when no answer came, or the panel refused to send), the hub's code when
// the answer had one, the hub's message (shown only for an answer without a
// code; see failureText in contentPhaseF), and for unknown_package the
// package the machine's catalog lacks, when the answer named a valid one.
export interface PackagesFailure {
  status: number
  code: string | null
  message: string
  name: string | null
}

export function packagesFailureOf(err: unknown): PackagesFailure {
  if (err instanceof ApiError) {
    const code = err.code ?? null
    const named = code === 'unknown_package' && isRecord(err.body) && isPackageName(err.body.name) ? err.body.name : null
    return { status: err.status, code, message: err.message, name: named }
  }
  return { status: 0, code: null, message: err instanceof Error ? err.message : String(err), name: null }
}

// ---------------------------------------------------------------------------
// Calls. Every body has exactly the keys below: the hub refuses any other
// key. Create, send and cancel carry an Idempotency-Key (the routes' cache
// policy, design note section 6); options, list and get do not.

function packagesPath(machine: string, ...rest: string[]): string {
  return [`/api/v1/machines/${encodeURIComponent(machine)}/packages`, ...rest].join('/')
}

// The CSRF double-submit cookie, read as http.ts reads it.
function csrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)envmgr_csrf=([^;]*)/)
  return match ? decodeURIComponent(match[1]) : ''
}

// errorOf turns a failed answer into an ApiError with http.ts's rules: the
// {"error", "code"} body, and a 401 that is not a failed TOTP re-check means
// the session is gone (the page goes to /login).
async function errorOf(response: Response): Promise<ApiError> {
  const parsed: unknown = await response.json().catch(() => null)
  const body = isRecord(parsed) ? parsed : undefined
  const message = body && typeof body.error === 'string' && body.error !== ''
    ? body.error
    : response.statusText || `HTTP ${response.status}`
  const code = body && typeof body.code === 'string' && body.code !== '' ? body.code : undefined
  if (response.status === 401 && message !== TOTP_FAILURE_MESSAGE) {
    window.location.href = '/login'
    return new ApiError(401, 'Unauthorized')
  }
  return new ApiError(response.status, message, code, body)
}

// postWithKey is http.ts's request for a POST that carries an
// Idempotency-Key: http.ts takes no extra header, so the same rules are
// applied here (JSON, CSRF header, same-origin credentials, errors).
async function postWithKey<T>(path: string, body: unknown, key: string, signal?: AbortSignal): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json', 'Idempotency-Key': key }
  const token = csrfToken()
  if (token) {
    headers['X-CSRF-Token'] = token
  }
  const response = await fetch(path, {
    method: 'POST',
    headers,
    signal,
    body: JSON.stringify(body),
    credentials: 'same-origin',
  })
  if (!response.ok) {
    throw await errorOf(response)
  }
  // A 2xx answer means the hub acted: an unreadable body is read as nothing.
  return (await response.json().catch(() => null)) as T
}

function checkKey(key: string): void {
  if (!isIdempotencyKey(key)) {
    throw new Error('invalid idempotency key')
  }
}

// fetchPackagesOptions asks the machine for its package file's groups and
// its built-in catalog's names. It reads only: no key.
export async function fetchPackagesOptions(machine: string, signal?: AbortSignal): Promise<PackagesOptionsResponse> {
  const body: PackagesOptionsRequest = {}
  return request<PackagesOptionsResponse>(packagesPath(machine, 'options'), { method: 'POST', body, signal })
}

// createPackagesRequest sends a request to the machine at once (a session,
// after the TOTP re-check): 202 with the request. The selection and the code
// are checked here, before any request.
export async function createPackagesRequest(
  machine: string,
  selection: PackagesSelection,
  totpCode: string,
  idempotencyKey: string = newIdempotencyKey(),
  signal?: AbortSignal,
): Promise<PackageRequest> {
  if (!isValidSelection(selection)) {
    throw new Error('invalid package selection')
  }
  if (!isTotpCode(totpCode)) {
    throw new Error('a 6-digit TOTP code is required')
  }
  checkKey(idempotencyKey)
  const body: PackagesCreateRequest = selection.kind === 'groups'
    ? { packageGroups: [...selection.names], totpCode }
    : { packageNames: [...selection.names], totpCode }
  return postWithKey<PackageRequest>(packagesPath(machine, 'requests'), body, idempotencyKey, signal)
}

// sendPackagesRequest sends a held request (a token's draft) to the machine
// after the TOTP re-check: 202 with the request.
export async function sendPackagesRequest(
  machine: string,
  id: string,
  totpCode: string,
  idempotencyKey: string = newIdempotencyKey(),
  signal?: AbortSignal,
): Promise<PackageRequest> {
  if (!isRequestId(id)) {
    throw new Error('invalid request id')
  }
  if (!isTotpCode(totpCode)) {
    throw new Error('a 6-digit TOTP code is required')
  }
  checkKey(idempotencyKey)
  const body: PackagesSendRequest = { totpCode }
  return postWithKey<PackageRequest>(packagesPath(machine, 'requests', id, 'send'), body, idempotencyKey, signal)
}

// cancelPackagesRequest cancels a held request on the hub, or asks the
// machine to cancel a request that is not running yet: 200 with the state.
export async function cancelPackagesRequest(
  machine: string,
  id: string,
  idempotencyKey: string = newIdempotencyKey(),
  signal?: AbortSignal,
): Promise<PackagesCancelResponse> {
  if (!isRequestId(id)) {
    throw new Error('invalid request id')
  }
  checkKey(idempotencyKey)
  const body: PackagesCancelRequest = {}
  return postWithKey<PackagesCancelResponse>(packagesPath(machine, 'requests', id, 'cancel'), body, idempotencyKey, signal)
}

// fetchPackagesRequests lists the hub's records of the machine's requests,
// newest first, at most 50.
export async function fetchPackagesRequests(machine: string, signal?: AbortSignal): Promise<PackagesListResponse> {
  return request<PackagesListResponse>(packagesPath(machine, 'requests'), { signal })
}

export async function fetchPackagesRequest(machine: string, id: string, signal?: AbortSignal): Promise<PackageRequest> {
  if (!isRequestId(id)) {
    throw new Error('invalid request id')
  }
  return request<PackageRequest>(packagesPath(machine, 'requests', id), { signal })
}
