// Wire types of the hub's /api/v1 answers. They follow the Go JSON encoding
// exactly: a field tagged omitempty may be missing, and a Go nil slice
// arrives as null. An inventory comes from a child the hub does not fully
// trust, so its arrays are typed nullable and every reader guards them.

export interface InventoryShell {
  kind: string
  path: string
  hookInstalled: boolean
}

export interface MachineSystem {
  os: string
  arch: string
  // Missing on Windows and macOS (omitempty): only Linux reports a distro.
  distroId?: string
  distroVersion?: string
  wsl?: boolean
  hostname: string
  envmgrVersion: string
  shells?: InventoryShell[] | null
  selectedProfile?: string
}

export interface Machine {
  name: string
  role: string
  // A current hub always sends an array; an older one omits the field when
  // the machine holds no grant, so readers use `caps ?? []`.
  caps?: string[] | null
  enrolledAt: string
  lastSeen?: string
  online: boolean
  system?: MachineSystem | null
}

export interface MachinesResponse {
  machines: Machine[]
}

export interface InventoryProfile {
  name: string
  varNames: string[] | null
  hostsEntryCount: number
  remoteWritten: boolean
  hasReferences: boolean
  // Phase G: the profile's config-server source (only for a profile with
  // one), or configInvalid when the hub dropped the machine's block; never
  // both.
  config?: InventoryConfig
  configInvalid?: boolean
}

// ConfigKeyState is the key state a machine reports for a config-server
// source: a parent-set source is only ever stored or missing.
export type ConfigKeyState = 'stored' | 'env' | 'missing' | 'unknown'

// ConfigSetBy says who set a config-server source: the person at the
// machine (local) or the parent (config.attach).
export type ConfigSetBy = 'local' | 'parent'

// InventoryConfig is a profile's config-server source as the machine reads
// it from files only: names, codes and times, never a value or a key
// (remote.InventoryConfig). remoteNames is empty for a locked profile.
export interface InventoryConfig {
  type: 'config-server'
  server: string
  serverHidden?: boolean
  app: string
  env: string
  setBy: ConfigSetBy
  needsAccept?: boolean
  keyState: ConfigKeyState
  keyScope?: 'app' | 'server'
  lastOkAt?: string
  cachedAt?: string
  lastError?: string
  lastErrorAt?: string
  remoteCount: number
  remoteNames: string[] | null
  remoteNamesCut?: boolean
  noCache?: boolean
}

// One line of a managed hosts block group: an address and its names. Lists
// come from the child as uploaded (the hub checked them), so a null list is
// read as empty.
export interface InventoryHostsEntry {
  ip: string
  hostnames: string[] | null
}

export interface InventoryHostsGroup {
  name: string
  enabled: boolean
  entries: InventoryHostsEntry[] | null
}

// The hosts part of an inventory. groups (the entries of the managed block)
// is sent only by a machine that granted this parent hosts editing, and is
// left out by an older envmgr; truncated says the machine cut the list at its
// bounds (64 groups, 256 entries per group, 1024 in all, 16 names per entry).
export interface InventoryHosts {
  hasManagedBlock: boolean
  groupCount: number
  appliedProfile?: string
  groups?: InventoryHostsGroup[] | null
  truncated?: boolean
}

// InventoryDotfilesDetail is the repository's git state (phase E), sent only
// while the machine allows dotfiles control, its agent is not privileged and
// its registered folder passes the safety check. ahead and behind compare
// with the remote-tracking branch as of the last fetch (no fetch runs), so
// every screen labels them "since the last fetch". It comes from the child
// as uploaded: every field may be missing, and readers guard them.
export interface InventoryDotfilesDetail {
  // true when the registered folder is not a git work tree: the git fields
  // then mean nothing and the panel shows none of them. Older machines never
  // send it.
  notGit?: boolean
  branch?: string
  // The first 12 hex digits of HEAD.
  head?: string
  // A name such as "origin/main", never a URL.
  upstream?: string
  ahead?: number
  behind?: number
  // Changed tracked files.
  dirty?: number
  // Entries not in place; left out when the machine did not count them
  // (too many entries, or its time ran out), which the panel shows as not
  // counted, never as 0.
  notInPlace?: number
}

export interface InventoryDotfiles {
  registered: boolean
  linksOk: number
  linksBroken: number
  // Missing without the machine's dotfiles allowance, and from older envmgr.
  detail?: InventoryDotfilesDetail | null
}

export interface InventoryPackages {
  packageFileExists: boolean
}

export interface InventoryResult {
  system: MachineSystem
  profiles: InventoryProfile[] | null
  hosts?: InventoryHosts | null
  dotfiles?: InventoryDotfiles | null
  packages?: InventoryPackages | null
  hash?: string
  collectedAt: string
}

export interface MachineDetail {
  name: string
  role: string
  caps?: string[] | null
  enrolledAt: string
  lastSeen?: string
  online: boolean
  // Missing until the machine uploaded an inventory (or without the grant).
  inventory?: InventoryResult | null
}

export interface ProfileSummary {
  machine: string
  name: string
  varNames: string[] | null
  hostsEntryCount: number
  remoteWritten: boolean
  hasReferences: boolean
  locked: boolean
  // Phase G: see InventoryProfile.
  config?: InventoryConfig
  configInvalid?: boolean
}

export interface ProfilesResponse {
  profiles: ProfileSummary[]
}

export interface ProfileInstance {
  machine: string
  varNames: string[] | null
  hostsEntryCount: number
  remoteWritten: boolean
  hasReferences: boolean
  locked: boolean
  // Phase G: see InventoryProfile.
  config?: InventoryConfig
  configInvalid?: boolean
}

export interface ProfileDetailResponse {
  name: string
  instances: ProfileInstance[]
}

// RevealRequest is what the reveal dialog knows; the profile travels in the
// URL path only.
export interface RevealRequest {
  profile: string
  machine: string
  variable: string
  totpCode: string
}

// RevealBody is exactly the hub's reveal request struct: its strict decoder
// refuses any other field.
export interface RevealBody {
  machine: string
  variable: string
  totpCode: string
}

export interface RevealResponse {
  value: string
}

export interface WriteResponse {
  ok: boolean
}

export interface SetVariableRequest {
  variable: string
  value: string
}

export interface UnsetVariableRequest {
  variable: string
}

export interface LoginRequest {
  // Phase G (G1): the admin username. Optional until the login form sends it
  // (wp-layout); the hub counts a login without one as a failure.
  username?: string
  password: string
  totpCode?: string
  recoveryCode?: string
}

export interface LoginResponse {
  csrfToken: string
  // Phase G (G1): the signed-in admin's username; missing from an older hub.
  username?: string
}

// Hosts write results (phase C3): the child's own answer for a hosts
// operation — diff, backup and warning metadata, never profile values.
export interface HostsResult {
  path: string
  changed?: boolean
  diff?: string
  backup?: string
  warning?: string
  applied?: string[]
}

export interface HostsWriteResponse {
  ok: boolean
  hosts?: HostsResult
}

export interface RemoveGrantRequest {
  totpCode: string
}

// RemoveGrantResponse is the answer of a grant removal. For the packages
// grant the hub adds how many held drafts it cancelled and what happened to
// the machine's open request (none, cancelled, running, not_reached,
// unknown); the panel explains them with its own texts.
export interface RemoveGrantResponse {
  ok: boolean
  cancelledDrafts?: number
  openRequest?: string
}

// AttachSourceResponse is the answer of PUT
// /api/v1/machines/{machine}/profiles/{profile}/source (phase G): what the
// machine reported after config.attach. source.setBy is "local" only for an
// equal source the person at the machine set, left as it was.
export interface AttachSourceResponse {
  changed: boolean
  keyState: 'stored' | 'missing'
  needsAccept: boolean
  source: {
    type: 'config-server'
    server: string
    app: string
    env: string
    setBy: ConfigSetBy
  }
}

// First-run admin setup (phase G, G4; /api/v1/setup routes, section 15.4).
// These routes live outside the session and token flow.

// SetupState is the hub's setup state; "none" never reaches the panel (the
// routes answer 404 once an admin exists).
export type SetupState = 'open' | 'expired' | 'disabled' | 'off'

// SetupStage is the stage of the caller's setup session ("code" without one).
export type SetupStage = 'code' | 'account' | 'verify' | 'codes'

// SetupStatusResponse is GET /api/v1/setup. stage and loopback come with
// "open" only, expiresAt only before the code expired, username from the
// verify stage on.
export interface SetupStatusResponse {
  state: SetupState
  stage?: SetupStage
  expiresAt?: string
  loopback?: boolean
  username?: string
}

// SetupStartRequest is POST /api/v1/setup/start: the code serve printed.
export interface SetupStartRequest {
  code: string
}

export interface SetupStartResponse {
  stage: 'account'
  csrfToken: string
  sessionExpiresAt: string
}

// SetupAccountRequest is POST /api/v1/setup/account; it answers
// SetupTotpResponse.
export interface SetupAccountRequest {
  username: string
  password: string
}

// SetupQr is the QR module matrix of the otpauth URI: size rows of size
// characters "0"/"1" (row-major, "1" dark), without the quiet zone.
export interface SetupQr {
  size: number
  rows: string[]
}

// SetupTotpResponse is GET /api/v1/setup/totp and the answer of the account
// step.
export interface SetupTotpResponse {
  stage: 'verify'
  username: string
  totpSecret: string
  otpauthURI: string
  qr: SetupQr
}

export interface SetupVerifyRequest {
  totpCode: string
}

// SetupCodesResponse answers POST /api/v1/setup/verify and
// POST /api/v1/setup/codes: the current set of 10 formatted recovery codes.
export interface SetupCodesResponse {
  stage: 'codes'
  recoveryCodes: string[]
}

export interface SetupFinishRequest {
  savedRecoveryCodes: boolean
}

// SetupFinishResponse is the LoginResponse shape when the hub made the login
// session, or { username, signInRequired: true } when it did not.
export interface SetupFinishResponse {
  username: string
  csrfToken?: string
  signInRequired?: boolean
}

// SetupCancelResponse answers POST /api/v1/setup/cancel.
export interface SetupCancelResponse {
  stage: 'code'
}
