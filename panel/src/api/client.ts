import { request } from './http'
import { SESSION_PATH, SETUP_REQUIRED_CODE } from './session'
import type { SessionProbe, SessionProbeResult, SessionResponse } from './session'
import type {
  LoginRequest,
  LoginResponse,
  MachinesResponse,
  MachineDetail,
  ProfilesResponse,
  ProfileDetailResponse,
  RemoveGrantRequest,
  RemoveGrantResponse,
  RevealBody,
  RevealRequest,
  RevealResponse,
  SetVariableRequest,
  UnsetVariableRequest,
  WriteResponse,
  HostsWriteResponse,
} from './types'

export async function login(
  data: LoginRequest,
  signal?: AbortSignal,
): Promise<LoginResponse> {
  return request<LoginResponse>('/api/v1/login', { method: 'POST', body: data, signal })
}

// logout answers 204 without a body.
export async function logout(): Promise<void> {
  await request<void>('/api/v1/logout', { method: 'POST' })
}

async function jsonObject(response: Response): Promise<Record<string, unknown> | null> {
  const body: unknown = await response.json().catch(() => null)
  return body !== null && typeof body === 'object' && !Array.isArray(body) ? (body as Record<string, unknown>) : null
}

// probeFailure reads a failed probe: 401 is no session, a 503 whose body
// has code "setup_required" is a hub without an admin (phase G), anything
// else is 'unreachable'.
async function probeFailure(response: Response): Promise<SessionProbeResult> {
  if (response.status === 401) {
    return 'unauthenticated'
  }
  if (response.status === 503) {
    const body = await jsonObject(response)
    return body?.code === SETUP_REQUIRED_CODE ? 'setup_required' : 'unreachable'
  }
  return 'unreachable'
}

// getSession asks the hub whether this browser still holds a valid session.
// It calls fetch itself instead of request(): a 401 here is an answer (no
// session), not a lost session, so it must not send the page to /login,
// which probes again on load and would loop. It never throws: a network
// error, a 5xx or any other unexpected answer is 'unreachable'. The
// username comes only with 'authenticated', and only when the hub sent a
// non-empty one.
export async function getSession(signal?: AbortSignal): Promise<SessionProbe> {
  let response: Response
  try {
    response = await fetch(SESSION_PATH, {
      method: 'GET',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
      signal,
    })
  } catch {
    return { result: 'unreachable' }
  }
  if (!response.ok) {
    return { result: await probeFailure(response) }
  }
  const body = (await jsonObject(response)) as Partial<SessionResponse> | null
  if (body?.authenticated !== true) {
    return { result: 'unreachable' }
  }
  const username = typeof body.username === 'string' && body.username !== '' ? body.username : undefined
  return { result: 'authenticated', username }
}

export async function fetchMachines(signal?: AbortSignal): Promise<MachinesResponse> {
  return request<MachinesResponse>('/api/v1/machines', { signal })
}

export async function fetchMachine(name: string, signal?: AbortSignal): Promise<MachineDetail> {
  return request<MachineDetail>(`/api/v1/machines/${encodeURIComponent(name)}`, { signal })
}

export async function fetchProfiles(signal?: AbortSignal): Promise<ProfilesResponse> {
  return request<ProfilesResponse>('/api/v1/profiles', { signal })
}

export async function fetchProfile(name: string, signal?: AbortSignal): Promise<ProfileDetailResponse> {
  return request<ProfileDetailResponse>(`/api/v1/profiles/${encodeURIComponent(name)}`, { signal })
}

// revealValue posts the three fields the hub's reveal struct accepts and
// nothing else: its decoder refuses unknown fields, and the profile is
// already in the path. The body is built field by field so a field added to
// RevealRequest later cannot leak into it.
export async function revealValue(data: RevealRequest, signal?: AbortSignal): Promise<RevealResponse> {
  const body: RevealBody = { machine: data.machine, variable: data.variable, totpCode: data.totpCode }
  return request<RevealResponse>(
    `/api/v1/profiles/${encodeURIComponent(data.profile)}/reveal`,
    { method: 'POST', body, signal },
  )
}

function profilePath(machine: string, profile: string): string {
  return `/api/v1/machines/${encodeURIComponent(machine)}/profiles/${encodeURIComponent(profile)}`
}

// Profile writes (phase C2): relayed by the hub to the named machine.
export async function setProfileVariable(
  profile: string,
  machine: string,
  variable: string,
  value: string,
  signal?: AbortSignal,
): Promise<WriteResponse> {
  const body: SetVariableRequest = { variable, value }
  return request<WriteResponse>(`${profilePath(machine, profile)}/set`, { method: 'POST', body, signal })
}

export async function unsetProfileVariable(
  profile: string,
  machine: string,
  variable: string,
  signal?: AbortSignal,
): Promise<WriteResponse> {
  const body: UnsetVariableRequest = { variable }
  return request<WriteResponse>(`${profilePath(machine, profile)}/unset`, { method: 'POST', body, signal })
}

export async function deleteProfile(
  profile: string,
  machine: string,
  signal?: AbortSignal,
): Promise<WriteResponse> {
  return request<WriteResponse>(profilePath(machine, profile), { method: 'DELETE', signal })
}

// Hosts writes (phase C3): relayed by the hub behind the machine's hosts
// grant. Apply/unapply carry a TOTP re-check in the body; dry runs return
// the child's diff without writing.
export async function applyProfileHosts(
  profile: string,
  machine: string,
  totpCode: string,
  dryRun: boolean,
  signal?: AbortSignal,
): Promise<HostsWriteResponse> {
  return request<HostsWriteResponse>(`${profilePath(machine, profile)}/apply`, {
    method: 'POST',
    body: { totpCode, dryRun },
    signal,
  })
}

export async function hostsUnapply(
  machine: string,
  totpCode: string,
  dryRun: boolean,
  signal?: AbortSignal,
): Promise<HostsWriteResponse> {
  return request<HostsWriteResponse>(`/api/v1/machines/${encodeURIComponent(machine)}/hosts/apply`, {
    method: 'POST',
    body: { totpCode, dryRun },
    signal,
  })
}

export interface HostsAddEntry {
  ip: string
  hostnames: string[]
  group?: string
  dryRun?: boolean
}

export async function hostsAdd(
  machine: string,
  data: HostsAddEntry,
  signal?: AbortSignal,
): Promise<HostsWriteResponse> {
  return request<HostsWriteResponse>(`/api/v1/machines/${encodeURIComponent(machine)}/hosts`, {
    method: 'POST',
    body: data,
    signal,
  })
}

export async function hostsRemove(
  machine: string,
  hostname: string,
  group: string,
  dryRun: boolean,
  signal?: AbortSignal,
): Promise<HostsWriteResponse> {
  return request<HostsWriteResponse>(
    `/api/v1/machines/${encodeURIComponent(machine)}/hosts/${encodeURIComponent(hostname)}`,
    { method: 'DELETE', body: { group, dryRun }, signal },
  )
}

export async function hostsSetGroupEnabled(
  machine: string,
  group: string,
  enable: boolean,
  dryRun: boolean,
  signal?: AbortSignal,
): Promise<HostsWriteResponse> {
  return request<HostsWriteResponse>(
    `/api/v1/machines/${encodeURIComponent(machine)}/hosts/${encodeURIComponent(group)}/enabled`,
    { method: 'POST', body: { enable, dryRun }, signal },
  )
}

// Grant removal (phase C7): remove-only, behind a TOTP re-check. There is
// deliberately no add-grant API.
export async function removeGrant(
  machine: string,
  cap: string,
  totpCode: string,
  signal?: AbortSignal,
): Promise<RemoveGrantResponse> {
  const body: RemoveGrantRequest = { totpCode }
  return request<RemoveGrantResponse>(
    `/api/v1/machines/${encodeURIComponent(machine)}/grants/${encodeURIComponent(cap)}`,
    { method: 'DELETE', body, signal },
  )
}
