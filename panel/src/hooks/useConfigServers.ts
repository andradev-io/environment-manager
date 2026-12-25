import { fetchConfigServers } from '../api/configServers'
import type { SavedServer } from '../api/configServers'
import { useApiResource } from './useApiResource'

const NONE: readonly SavedServer[] = []

export function useConfigServers(): {
  servers: readonly SavedServer[]
  loading: boolean
  error: string | null
  refresh: () => void
} {
  const { data, loading, error, refresh } = useApiResource((signal) => fetchConfigServers(signal))
  return { servers: data?.servers ?? NONE, loading, error, refresh }
}
