import { fetchInvites } from '../api/invites'
import type { InvitesResponse } from '../api/invites'
import { useApiResource } from './useApiResource'
import type { ApiResource } from './useApiResource'

export function useInvites(): ApiResource<InvitesResponse> {
  return useApiResource((signal) => fetchInvites(signal))
}
