export interface MachineSystem {
  os: string
  arch: string
  distroId: string
  distroVersion: string
  hostname: string
  envmgrVersion: string
}

export interface Machine {
  name: string
  role: string
  caps: string[]
  enrolledAt: string
  lastSeen?: string
  online: boolean
  system: MachineSystem | null
}

export interface MachinesResponse {
  machines: Machine[]
}

export interface InventoryProfile {
  name: string
  varNames: string[]
  hostsEntryCount: number
  remoteWritten: boolean
  hasReferences: boolean
}

export interface InventoryHosts {
  hasManagedBlock: boolean
  groupCount: number
  appliedProfile?: string
}

export interface InventoryDotfiles {
  registered: boolean
  linksOk: number
  linksBroken: number
}

export interface InventoryPackages {
  packageFileExists: boolean
}

export interface InventoryResult {
  system: MachineSystem
  profiles: InventoryProfile[]
  hosts: InventoryHosts | null
  dotfiles: InventoryDotfiles | null
  packages: InventoryPackages | null
  collectedAt: string
}

export interface MachineDetail {
  name: string
  role: string
  caps: string[]
  enrolledAt: string
  lastSeen?: string
  online: boolean
  inventory: InventoryResult | null
}

export interface ProfileSummary {
  machine: string
  name: string
  varNames: string[]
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
  varNames: string[]
  hostsEntryCount: number
  remoteWritten: boolean
  hasReferences: boolean
  locked: boolean
}

export interface ProfileDetailResponse {
  name: string
  instances: ProfileInstance[]
}

export interface RevealRequest {
  profile: string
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

export interface ApiError {
  error: string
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
