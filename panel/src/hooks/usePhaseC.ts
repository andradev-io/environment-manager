import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchAudit, fetchTags, fetchTemplates } from '../api/phasec'
import type { AuditEntry, TagsResponse, TemplatesResponse } from '../api/phasec'

// Shared list-fetch hook pattern for the phase C screens: mirrors
// useMachines/useProfiles with a refresh trigger and abort handling.
function usePhaseCList<T>(fetcher: (signal: AbortSignal) => Promise<T>, deps: unknown[] = []): {
  data: T | null
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const [data, setData] = useState<T | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [trigger, setTrigger] = useState(0)
  const mountedRef = useRef(true)

  const refresh = useCallback(() => {
    setTrigger((t) => t + 1)
  }, [])

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()

    void (async () => {
      try {
        const res = await fetcher(controller.signal)
        if (!controller.signal.aborted && mountedRef.current) {
          setData(res)
          setError(null)
          setLoading(false)
        }
      } catch (err) {
        if (!controller.signal.aborted && mountedRef.current) {
          setError(err instanceof Error ? err.message : String(err))
          setLoading(false)
        }
      }
    })()

    return () => {
      controller.abort()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [trigger, ...deps])

  return { data, loading, error, refresh }
}

export function useAudit(limit: number): {
  entries: AuditEntry[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = usePhaseCList<AuditEntry[]>((signal) => fetchAudit(limit, signal), [limit])
  return { entries: data ?? [], loading, error, refresh }
}

export function useTags(): {
  tags: Record<string, string[]>
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = usePhaseCList<TagsResponse>((signal) => fetchTags(signal))
  return { tags: data?.tags ?? {}, loading, error, refresh }
}

export function useTemplates(): {
  templates: TemplatesResponse['templates']
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = usePhaseCList<TemplatesResponse>((signal) => fetchTemplates(signal))
  return { templates: data?.templates ?? [], loading, error, refresh }
}
