import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchTokens, fetchSubscriptions, fetchDeliveries } from '../api/phaseD'
import type {
  TokenInfo,
  TokensResponse,
  Subscription,
  SubscriptionsResponse,
  Delivery,
  DeliveriesResponse,
} from '../api/phaseD'

// Shared list-fetch hook pattern for the phase D screens: mirrors
// usePhaseC with a refresh trigger and abort handling.
function usePhaseDList<T>(fetcher: (signal: AbortSignal) => Promise<T>, deps: unknown[] = []): {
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

export function useTokens(): {
  tokens: TokenInfo[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = usePhaseDList<TokensResponse>((signal) => fetchTokens(signal))
  return { tokens: data?.tokens ?? [], loading, error, refresh }
}

export function useSubscriptions(): {
  subscriptions: Subscription[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = usePhaseDList<SubscriptionsResponse>((signal) => fetchSubscriptions(signal))
  return { subscriptions: data?.subscriptions ?? [], loading, error, refresh }
}

export function useDeliveries(id: string | null): {
  deliveries: Delivery[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = usePhaseDList<DeliveriesResponse>(
    (signal) => (id ? fetchDeliveries(id, signal) : Promise.resolve({ deliveries: [] })),
    [id],
  )
  return { deliveries: data?.deliveries ?? [], loading: loading && id !== null, error, refresh }
}
