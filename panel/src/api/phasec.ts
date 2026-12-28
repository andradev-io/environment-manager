import { request } from './http'
import type { WriteResponse } from './types'

// Phase C endpoints (audit, tags, fan-out, templates).

// AuditEntry is one line of the hub's audit log. Names only, never a value:
// tags are set for fan-out writes and tag changes; group and target name the
// object of a hosts, grant, template, token or webhook operation (the hosts
// group; the grant, token, template, subscription or delivery, or the
// hostnames of a hosts entry).
export interface AuditEntry {
  ts: string
  who: string
  machine: string
  op: string
  profile?: string
  variable?: string
  tags?: string[]
  group?: string
  target?: string
  // Phase G: the config-server app and env of profiles.source-attach
  // (target holds its server).
  app?: string
  env?: string
  // server is the URL of a config server saved or deleted in the panel
  // (target is its name).
  server?: string
  // role and grants are what an invite gives (target is the machine name).
  role?: string
  grants?: string[]
  result: 'ok' | 'error'
  error?: string
}

// AuditPage is one page of GET /api/v1/audit: entries newest first, and
// `next`, the cursor for the page of older entries (missing on the last page).
export interface AuditPage {
  entries: AuditEntry[]
  next?: string
}

export interface AuditQuery {
  limit: number
  before?: string
}

export interface TagsResponse {
  tags: Record<string, string[] | null>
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

// TemplateVars is the PUT body's variable set: a string sets the value, null
// keeps the value stored on the parent (the panel never sees stored values,
// so it cannot send them back). A variable left out is removed.
export type TemplateVars = Record<string, string | null>

export interface PutTemplateRequest {
  vars: TemplateVars
}

export interface PutTemplateOptions {
  // create makes the PUT a create-only call (?create=1): the hub answers 409
  // instead of overwriting a template that already exists.
  create?: boolean
}

export async function fetchAudit({ limit, before }: AuditQuery, signal?: AbortSignal): Promise<AuditPage> {
  const params = new URLSearchParams({ limit: String(limit) })
  if (before) {
    params.set('before', before)
  }
  const page = await request<AuditPage>(`/api/v1/audit?${params.toString()}`, { signal })
  return { entries: page.entries ?? [], next: page.next || undefined }
}

// The largest page the hub serves; export reads the whole log with it.
const EXPORT_PAGE_SIZE = 1000

// fetchAllAuditEntries pages through the whole audit log (the current file
// and the rotated ones) and returns it oldest first. It stops with an error
// instead of looping when the hub hands back a cursor it already gave.
export async function fetchAllAuditEntries(signal?: AbortSignal): Promise<AuditEntry[]> {
  const pages: AuditEntry[][] = []
  const seen = new Set<string>()
  let before: string | undefined
  for (;;) {
    const page = await fetchAudit({ limit: EXPORT_PAGE_SIZE, before }, signal)
    pages.push(page.entries)
    if (!page.next || page.entries.length === 0) {
      break
    }
    if (seen.has(page.next)) {
      throw new Error('the audit log did not advance while paging; export stopped')
    }
    seen.add(page.next)
    before = page.next
  }
  return pages.flat().reverse()
}

// toJsonLines renders entries as JSON Lines: one entry per line.
export function toJsonLines(entries: readonly AuditEntry[]): string {
  return entries.map((entry) => `${JSON.stringify(entry)}\n`).join('')
}

// exportAuditJsonl is the Audit page's Export: every entry, oldest first,
// as JSON Lines.
export async function exportAuditJsonl(signal?: AbortSignal): Promise<string> {
  return toJsonLines(await fetchAllAuditEntries(signal))
}

export async function fetchTags(signal?: AbortSignal): Promise<TagsResponse> {
  return request<TagsResponse>('/api/v1/tags', { signal })
}

export async function setTags(machine: string, tags: string[], signal?: AbortSignal): Promise<WriteResponse> {
  const body: SetTagsRequest = { machine, tags }
  return request<WriteResponse>('/api/v1/tags', { method: 'POST', body, signal })
}

export async function fanoutUse(data: FanoutRequest, signal?: AbortSignal): Promise<FanoutResponse> {
  return request<FanoutResponse>('/api/v1/fanout/use', { method: 'POST', body: data, signal })
}

export async function fanoutUnset(data: FanoutRequest, signal?: AbortSignal): Promise<FanoutResponse> {
  return request<FanoutResponse>('/api/v1/fanout/unset', { method: 'POST', body: data, signal })
}

export async function fanoutDelete(data: FanoutRequest, signal?: AbortSignal): Promise<FanoutResponse> {
  return request<FanoutResponse>('/api/v1/fanout/delete', { method: 'POST', body: data, signal })
}

export async function fetchTemplates(signal?: AbortSignal): Promise<TemplatesResponse> {
  return request<TemplatesResponse>('/api/v1/templates', { signal })
}

export async function putTemplate(
  name: string,
  vars: TemplateVars,
  options: PutTemplateOptions = {},
  signal?: AbortSignal,
): Promise<WriteResponse> {
  const body: PutTemplateRequest = { vars }
  const query = options.create ? '?create=1' : ''
  return request<WriteResponse>(`/api/v1/templates/${encodeURIComponent(name)}${query}`, { method: 'PUT', body, signal })
}

export async function deleteTemplate(name: string, signal?: AbortSignal): Promise<WriteResponse> {
  return request<WriteResponse>(`/api/v1/templates/${encodeURIComponent(name)}`, { method: 'DELETE', signal })
}

export async function pushTemplate(tags: string[], template: string, signal?: AbortSignal): Promise<FanoutResponse> {
  const body: FanoutRequest = { tags, template }
  return request<FanoutResponse>('/api/v1/fanout/push-template', { method: 'POST', body, signal })
}
