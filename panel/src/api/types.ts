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
  lastSeen: string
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
  managedBlock: string
  appliedProfile: string | null
}

export interface InventoryDotfiles {
  repoUrl: string
  branch: string
  behind: number
  ahead: number
  linkCount: number
}

export interface InventoryPackage {
  id: string
  present: boolean
}

export interface InventoryPackages {
  filePresent: boolean
  groups: string[]
  packages: InventoryPackage[]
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
  lastSeen: string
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
  machine: string
  variable: string
  totpCode: string
}

export interface RevealResponse {
  value: string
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