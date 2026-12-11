import { useCallback, useEffect, useState } from 'react'

export interface ApiResource<T> {
  data: T | null
  // loading is true until the first answer (data or error) arrives: a page
  // shows its loading state only then, never on a later refresh.
  loading: boolean
  // fetching is true while any request is on its way, including a refresh
  // or a request for new deps (an audit page change).
  fetching: boolean
  error: string | null
  refresh: () => void
}

interface Settled<T> {
  key: string | null
  data: T | null
  error: string | null
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// useApiResource runs fetcher on mount, on every refresh() and whenever deps
// change (deps must be JSON values), aborting the request it replaces. A
// failed request keeps the last good data next to the error.
export function useApiResource<T>(
  fetcher: (signal: AbortSignal) => Promise<T>,
  deps: readonly unknown[] = [],
): ApiResource<T> {
  const [trigger, setTrigger] = useState(0)
  const [settled, setSettled] = useState<Settled<T>>({ key: null, data: null, error: null })
  // The request key names what the page asked for; the answer records the
  // key it belongs to, so fetching is derived instead of set in the effect.
  const requestKey = JSON.stringify([trigger, ...deps])

  const refresh = useCallback(() => {
    setTrigger((t) => t + 1)
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    void (async () => {
      try {
        const data = await fetcher(controller.signal)
        if (!controller.signal.aborted) {
          setSettled({ key: requestKey, data, error: null })
        }
      } catch (err) {
        if (!controller.signal.aborted) {
          setSettled((prev) => ({ key: requestKey, data: prev.data, error: messageOf(err) }))
        }
      }
    })()
    return () => {
      controller.abort()
    }
    // The fetcher is a new closure on every render; requestKey says when
    // the request really changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestKey])

  return {
    data: settled.data,
    loading: settled.key === null,
    fetching: settled.key !== requestKey,
    error: settled.error,
    refresh,
  }
}
