import type {
  ApiError,
  LoginRequest,
  LoginResponse,
  MachinesResponse,
  MachineDetail,
  ProfilesResponse,
  ProfileDetailResponse,
  RevealRequest,
  RevealResponse,
  SetVariableRequest,
  UnsetVariableRequest,
  WriteResponse,
} from './types'

function getCsrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)envmgr_csrf=([^;]*)/)
  return match ? decodeURIComponent(match[1]) : ''
}

async function handleResponse<T>(response: Response, path: string): Promise<T> {
  // A 401 on the login endpoint is just wrong credentials: let login() surface
  // the error instead of reloading the page and discarding the typed input.
  if (response.status === 401 && path !== '/api/v1/login') {
    window.location.href = '/login'
    throw new Error('Unauthorized')
  }

  if (!response.ok) {
    const body = await response.json().catch(() => ({ error: response.statusText })) as ApiError
    throw new Error(body.error || response.statusText)
  }

  return response.json() as Promise<T>
}

function buildHeaders(method: string): HeadersInit {
  const headers: HeadersInit = {
    'Content-Type': 'application/json',
  }

  if (method !== 'GET' && method !== 'HEAD') {
    const token = getCsrfToken()
    if (token) {
      headers['X-CSRF-Token'] = token
    }
  }

  return headers
}

async function request<T>(
  path: string,
  method: string,
  signal: AbortSignal | undefined,
  body?: unknown,
): Promise<T> {
  const response = await fetch(path, {
    method,
    headers: buildHeaders(method),
    signal,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })

  return handleResponse<T>(response, path)
}

export async function login(
  data: LoginRequest,
  signal?: AbortSignal,
): Promise<LoginResponse> {
  return request<LoginResponse>('/api/v1/login', 'POST', signal, data)
}

export async function logout(): Promise<void> {
  await request<void>('/api/v1/logout', 'POST', undefined)
}

export async function fetchMachines(signal?: AbortSignal): Promise<MachinesResponse> {
  return request<MachinesResponse>('/api/v1/machines', 'GET', signal)
}

export async function fetchMachine(name: string, signal?: AbortSignal): Promise<MachineDetail> {
  return request<MachineDetail>(`/api/v1/machines/${encodeURIComponent(name)}`, 'GET', signal)
}

export async function fetchProfiles(signal?: AbortSignal): Promise<ProfilesResponse> {
  return request<ProfilesResponse>('/api/v1/profiles', 'GET', signal)
}

export async function fetchProfile(name: string, signal?: AbortSignal): Promise<ProfileDetailResponse> {
  return request<ProfileDetailResponse>(`/api/v1/profiles/${encodeURIComponent(name)}`, 'GET', signal)
}

export async function revealValue(data: RevealRequest, signal?: AbortSignal): Promise<RevealResponse> {
  return request<RevealResponse>(
    `/api/v1/profiles/${encodeURIComponent(data.profile)}/reveal`,
    'POST',
    signal,
    data,
  )
}

// Profile writes (phase C2): relayed by the hub to the named machine.
export async function setProfileVariable(
  profile: string,
  machine: string,
  variable: string,
  value: string,
  signal?: AbortSignal,
): Promise<WriteResponse> {
  const data: SetVariableRequest = { variable, value }
  return request<WriteResponse>(
    `/api/v1/machines/${encodeURIComponent(machine)}/profiles/${encodeURIComponent(profile)}/set`,
    'POST',
    signal,
    data,
  )
}

export async function unsetProfileVariable(
  profile: string,
  machine: string,
  variable: string,
  signal?: AbortSignal,
): Promise<WriteResponse> {
  const data: UnsetVariableRequest = { variable }
  return request<WriteResponse>(
    `/api/v1/machines/${encodeURIComponent(machine)}/profiles/${encodeURIComponent(profile)}/unset`,
    'POST',
    signal,
    data,
  )
}

export async function deleteProfile(
  profile: string,
  machine: string,
  signal?: AbortSignal,
): Promise<WriteResponse> {
  return request<WriteResponse>(
    `/api/v1/machines/${encodeURIComponent(machine)}/profiles/${encodeURIComponent(profile)}`,
    'DELETE',
    signal,
  )
}