import { fetchAudit, fetchTags, fetchTemplates } from '../api/phasec'
import type { AuditEntry, TagsResponse, TemplatesResponse } from '../api/phasec'
import { useApiResource } from './useApiResource'

export function useAudit(limit: number, before?: string): {
  entries: AuditEntry[]
  // next is the cursor of the page of older entries; missing on the last page.
  next?: string
  loading: boolean
  fetching: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, fetching, error, refresh } = useApiResource(
    (signal) => fetchAudit({ limit, before }, signal),
    [limit, before ?? null],
  )
  return { entries: data?.entries ?? [], next: data?.next, loading, fetching, error, refresh }
}

export function useTags(): {
  tags: TagsResponse['tags']
  loading: boolean
  // fetching: a refresh is on its way, so `tags` may be about to change.
  fetching: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, fetching, error, refresh } = useApiResource((signal) => fetchTags(signal))
  return { tags: data?.tags ?? {}, loading, fetching, error, refresh }
}

export function useTemplates(): {
  templates: TemplatesResponse['templates']
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = useApiResource((signal) => fetchTemplates(signal))
  return { templates: data?.templates ?? [], loading, error, refresh }
}
