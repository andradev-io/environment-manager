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
// in a terminal (`envmgr packages pending approve`). Contracts only (phase F
// C0): the calls come with work package F-8.

// MIN_PACKAGES_VERSION is the first envmgr release that contains phase F: a
// machine reporting an older envmgrVersion cannot run `envmgr agent allow
// packages`, so the panel tells its user to update envmgr instead. It is the
// tag after phase E's 1.0.0-beta.6 and provisional: the release step corrects
// it when phase F ships under another tag
// (.claude/instructions/cut-a-release.md).
export const MIN_PACKAGES_VERSION = '1.0.0-beta.7'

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
// invalid_answer). not_implemented answers a hub built before the package
// routes were.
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
