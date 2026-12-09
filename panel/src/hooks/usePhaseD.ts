import { fetchTokens, fetchSubscriptions, fetchDeliveries } from '../api/phaseD'
import type { TokenInfo, Subscription, Delivery } from '../api/phaseD'
import { useApiResource } from './useApiResource'

export function useTokens(): {
  tokens: TokenInfo[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = useApiResource((signal) => fetchTokens(signal))
  return { tokens: data?.tokens ?? [], loading, error, refresh }
}

export function useSubscriptions(): {
  subscriptions: Subscription[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = useApiResource((signal) => fetchSubscriptions(signal))
  return { subscriptions: data?.subscriptions ?? [], loading, error, refresh }
}

// useDeliveries lists the attempt records of one subscription (newest first).
export function useDeliveries(id: string | null): {
  deliveries: Delivery[]
  loading: boolean
  fetching: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, fetching, error, refresh } = useApiResource(
    (signal) => (id ? fetchDeliveries(id, signal) : Promise.resolve({ deliveries: [] })),
    [id],
  )
  return { deliveries: data?.deliveries ?? [], loading: loading && id !== null, fetching, error, refresh }
}
