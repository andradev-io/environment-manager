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
  password: string
  totpCode?: string
  recoveryCode?: string
}

export interface LoginResponse {
  csrfToken: string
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
