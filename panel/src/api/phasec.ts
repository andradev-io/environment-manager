import type { WriteResponse } from './types'

// Phase C endpoints (audit, tags, fan-out, templates). Self-contained on
// purpose: client.ts is owned by another work package, so the CSRF cookie
// read and fetch conventions are re-implemented here with the same shape.

export interface AuditEntry {
  ts: string
  who: string
  machine: string
  op: string
  profile?: string
  variable?: string
  tags?: string[]
  result: 'ok' | 'error'
  error?: string
}

export interface TagsResponse {
  tags: Record<string, string[]>
}

export interface SetTagsRequest {
  machine: string
  tags: string[]
}

export interface FanoutRequest {
  tags: string[]
  profile?: string
  variable?: string
  value?: string
  template?: string
}

export interface FanoutResult {
  machine: string
  ok: boolean
  error?: string
  code?: string
  skipped?: boolean
  reason?: string
}

export interface FanoutResponse {
  results: FanoutResult[]
}

export interface TemplateSummary {
  name: string
  varNames: string[]
}

export interface TemplatesResponse {
  templates: TemplateSummary[]
}

export interface PutTemplateRequest {
  vars: Record<string, string>
}

function getCsrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)envmgr_csrf=([^;]*)/)
  return match ? decodeURIComponent(match[1]) : ''
}

async function handleResponse<T>(response: Response): Promise<T> {
  if (response.status === 401) {
    window.location.href = '/login'
    throw new Error('Unauthorized')
  }

  if (!response.ok) {
    const body = await response.json().catch(() => ({ error: response.statusText })) as { error?: string }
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
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const response = await fetch(path, {
    method,
    headers: buildHeaders(method),
    signal,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })

  return handleResponse<T>(response)
}

export async function fetchAudit(limit: number, signal?: AbortSignal): Promise<AuditEntry[]> {
  // The backend wraps the list: {"entries": [...]}.
  const res = await request<{ entries: AuditEntry[] }>(`/api/v1/audit?limit=${limit}`, 'GET', undefined, signal)
  return res.entries
}

// Raw audit export: the JSON as-is from the server, for a client-side blob
// download (Audit page Export button). Unlike fetchAudit it never redirects
// on 401; the caller surfaces the error.
export async function fetchAuditRaw(limit: number, signal?: AbortSignal): Promise<string> {
  const response = await fetch(`/api/v1/audit?limit=${limit}`, {
    method: 'GET',
    signal,
    credentials: 'same-origin',
  })
  if (!response.ok) {
    const body = await response.json().catch(() => ({ error: response.statusText })) as { error?: string }
    throw new Error(body.error || response.statusText)
  }
  return response.text()
}

export async function fetchTags(signal?: AbortSignal): Promise<TagsResponse> {
  return request<TagsResponse>('/api/v1/tags', 'GET', undefined, signal)
}

export async function setTags(machine: string, tags: string[], signal?: AbortSignal): Promise<WriteResponse> {
  const data: SetTagsRequest = { machine, tags }
  return request<WriteResponse>('/api/v1/tags', 'POST', data, signal)
}

export async function fanoutUse(data: FanoutRequest, signal?: AbortSignal): Promise<FanoutResponse> {
  return request<FanoutResponse>('/api/v1/fanout/use', 'POST', data, signal)
}

export async function fanoutUnset(data: FanoutRequest, signal?: AbortSignal): Promise<FanoutResponse> {
  return request<FanoutResponse>('/api/v1/fanout/unset', 'POST', data, signal)
}

export async function fanoutDelete(data: FanoutRequest, signal?: AbortSignal): Promise<FanoutResponse> {
  return request<FanoutResponse>('/api/v1/fanout/delete', 'POST', data, signal)
}

export async function fetchTemplates(signal?: AbortSignal): Promise<TemplatesResponse> {
  return request<TemplatesResponse>('/api/v1/templates', 'GET', undefined, signal)
}

export async function putTemplate(name: string, vars: Record<string, string>, signal?: AbortSignal): Promise<WriteResponse> {
  const data: PutTemplateRequest = { vars }
  return request<WriteResponse>(`/api/v1/templates/${encodeURIComponent(name)}`, 'PUT', data, signal)
}

export async function deleteTemplate(name: string, signal?: AbortSignal): Promise<WriteResponse> {
  return request<WriteResponse>(`/api/v1/templates/${encodeURIComponent(name)}`, 'DELETE', undefined, signal)
}

export async function pushTemplate(tags: string[], template: string, signal?: AbortSignal): Promise<FanoutResponse> {
  const data: FanoutRequest = { tags, template }
  return request<FanoutResponse>('/api/v1/fanout/push-template', 'POST', data, signal)
}
