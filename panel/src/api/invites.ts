// Invites: what `envmgr parent invite`, `invites` and `cancel` do. The join
// code comes back once, from createInvite; the list never holds it.

import { request } from './http'

export type InviteRole = 'rw' | 'ro'
export type InviteCap = 'inventory' | 'hosts'

export interface Invite {
  name: string
  role: string
  caps: string[]
  createdAt: string
  expiresAt: string
}

export interface InvitesResponse {
  invites: Invite[]
  // address is where new invites send a machine; empty when the hub has none
  // a machine could dial, and addressError then says what to do.
  address: string
  addressError?: string
  // loopback: only the hub's own machine can reach the address.
  loopback: boolean
}

export interface CreateInviteRequest {
  name: string
  role: InviteRole
  caps: InviteCap[]
  expires: string
  totp: string
}

export async function fetchInvites(signal?: AbortSignal): Promise<InvitesResponse> {
  return request<InvitesResponse>('/api/v1/invites', { signal })
}

export async function createInvite(body: CreateInviteRequest): Promise<{ code: string; invite: Invite }> {
  return request<{ code: string; invite: Invite }>('/api/v1/invites', { method: 'POST', body })
}

export async function cancelInvite(name: string): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>(`/api/v1/invites/${encodeURIComponent(name)}`, { method: 'DELETE' })
}
