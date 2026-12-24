// Test fixtures of the Packages tab, shaped like the hub's JSON (design note
// sections 6 and 8; internal/pkgrequest): fields tagged omitempty are left
// out when empty (draftedBy, lastHeardAt, plan, result), a Go nil slice
// arrives as null, errors are {"error", "code"} and a 409 unknown_package
// also carries "name". Used by tests only.

export const MACHINE = 'devbox'
export const BASE = `/api/v1/machines/${MACHINE}/packages`
export const LIST = `GET ${BASE}/requests`
export const OPTIONS = `POST ${BASE}/options`
export const CREATE = `POST ${BASE}/requests`
export const getOne = (id: string) => `GET ${BASE}/requests/${id}`
export const sendTo = (id: string) => `POST ${BASE}/requests/${id}/send`
export const cancelOf = (id: string) => `POST ${BASE}/requests/${id}/cancel`

// Request ids (32 hex) with distinct 8-digit prefixes, and a plan id.
export const REQ_A = 'a1b2c3d4e5f60718293a4b5c6d7e8f90'
export const REQ_B = 'b2c3d4e5f60718293a4b5c6d7e8f90a1'
export const REQ_C = 'c3d4e5f60718293a4b5c6d7e8f90a1b2'
export const PLAN_ID = '5e1f0c9a8b7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f'

// A Linux machine that allows package requests and runs a phase F envmgr.
export const grantedInventory = {
  system: {
    os: 'linux',
    arch: 'amd64',
    distroId: 'debian',
    distroVersion: '12',
    hostname: 'devbox',
    envmgrVersion: '1.0.0-beta.13',
    shells: null,
  },
  profiles: null,
  packages: { packageFileExists: true },
  hash: 'a1b2c3',
  collectedAt: '2026-12-09T08:59:00Z',
}

export const linuxPlan = {
  planId: PLAN_ID,
  items: [
    { name: 'git', status: 'install', manager: 'apt', id: 'git', bucket: '', elevated: true, sudo: true },
    { name: 'ripgrep', status: 'present', manager: 'apt', id: 'ripgrep', bucket: '', elevated: false, sudo: false },
    { name: 'neovim', status: 'needs_person', manager: '', id: '', bucket: '', elevated: false, sudo: false },
  ],
  steps: { install: 1, sudoValidate: true, refresh: false, sudoDrop: true },
}

// A Windows plan: choco items always need a person (decision 36), and no
// step is elevated.
export const windowsPlan = {
  planId: PLAN_ID,
  items: [
    { name: 'git', status: 'install', manager: 'winget', id: 'Git.Git', bucket: '', elevated: false, sudo: false },
    { name: 'sysinternals', status: 'needs_person', manager: 'choco', id: 'sysinternals', bucket: '', elevated: false, sudo: false },
  ],
  steps: { install: 1, sudoValidate: false, refresh: false, sudoDrop: false },
}

export const windowsResult = {
  exitCode: 3,
  reboot: false,
  newShell: true,
  items: [
    { name: 'git', outcome: 'installed', manager: 'winget', elevated: false },
    { name: 'sysinternals', outcome: 'needs_person', manager: 'choco', elevated: false },
  ],
}

// request builds one request object; overrides replace or add fields, and an
// override of undefined leaves the field out (omitempty).
export function request(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  const base: Record<string, unknown> = {
    id: REQ_A,
    machine: MACHINE,
    state: 'awaiting_approval',
    reason: '',
    spec: { packageGroups: ['base'] },
    requestedBy: 'admin',
    createdAt: '2026-12-09T09:00:00Z',
    updatedAt: '2026-12-09T09:00:05Z',
    lastHeardAt: '2026-12-09T09:00:05Z',
    overdue: false,
    unconfirmed: false,
    approved: false,
    plan: linuxPlan,
    message: 'waiting for approval at the machine (`envmgr packages pending approve`)',
  }
  const merged = { ...base, ...overrides }
  for (const [k, v] of Object.entries(merged)) {
    if (v === undefined) {
      delete merged[k]
    }
  }
  return merged
}

// A held draft an API token made: no plan, nothing reached the machine.
export const heldRequest = request({
  id: REQ_B,
  state: 'held',
  spec: { packageNames: ['git', 'jq'] },
  requestedBy: 'token:ci',
  draftedBy: 'token:ci',
  lastHeardAt: undefined,
  plan: undefined,
  message: 'held: waiting to be sent from the panel',
})

// The 202 answer of a session's create: sent, before the machine's report.
export const createdRequest = request({
  id: REQ_C,
  state: 'requested',
  spec: { packageGroups: ['base', 'dev'] },
  lastHeardAt: undefined,
  plan: undefined,
  message: 'sent to the machine; waiting for its answer',
})

export const optionsAnswer = {
  file: {
    found: true,
    invalid: false,
    needsReview: false,
    groups: [
      { name: 'base', items: 4 },
      { name: 'dev', items: 2 },
    ],
  },
  catalog: { id: 'builtin', revision: 12, names: ['git', 'ripgrep', 'neovim', 'jq'] },
}

export function listAnswer(...requests: Record<string, unknown>[]) {
  return { requests }
}

// errorBody is a hub error answer. Its text is never what the panel shows
// for a code: the tests give it a marker that must not appear.
export const HUB_TEXT = 'HUB-TEXT-NOT-SHOWN'

export function errorBody(code: string, extra: Record<string, unknown> = {}) {
  return { error: `${HUB_TEXT} ${code}`, code, ...extra }
}
