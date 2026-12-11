// Phase D endpoints (API tokens, webhook subscriptions, delivery log).

import { request } from './http'
import type { WriteResponse } from './types'

export interface TokenInfo {
  name: string
  prefix: string
  scopes: string[]
  createdAt: string
  expiresAt: string
  // Missing until the token is used for the first time.
  lastUsedAt?: string
}

export interface TokensResponse {
  tokens: TokenInfo[]
}

// CreateTokenRequest: creating a token re-asks TOTP (decision D10).
export interface CreateTokenRequest {
  name: string
  scopes: string[]
  expires: string
  totp: string
}

export interface CreateTokenResponse {
  token: string
  info: TokenInfo
}

export interface Subscription {
  id: string
  name: string
  url: string
  events: string[]
  createdAt: string
  hasSecret: boolean
}

export interface SubscriptionsResponse {
  subscriptions: Subscription[]
}

export interface CreateSubscriptionRequest {
  name: string
  url: string
  events: string[]
}

export interface CreateSubscriptionResponse {
  subscription: Subscription
  secret: string
}

// DeliveryStatus: an attempt that will be retried is "pending" (with
// nextRetryAt), the last one of a delivery that never got a 2xx is
// "failed", and a 2xx is "delivered".
export type DeliveryStatus = 'delivered' | 'pending' | 'failed'

// Delivery is ONE ATTEMPT record of the delivery log, as the hub lists them
// (newest first): every attempt of a delivery shares its id. It never holds
// the payload.
export interface Delivery {
  id: string
  subscription: string
  event: string
  attempt: number
  // One of DeliveryStatus; a value the panel does not know is shown as is.
  status: string
  httpStatus?: number
  nextRetryAt?: string
  ts: string
  error?: string
  // The delivery id this delivery sends again, when it is a resend.
  resendOf?: string
}

export interface DeliveriesResponse {
  deliveries: Delivery[]
}

// ResendResponse: the hub queues the stored payload as a NEW delivery and
// answers 202 with its id at once; the attempts run in the background.
export interface ResendResponse {
  deliveryId: string
}

export async function fetchTokens(signal?: AbortSignal): Promise<TokensResponse> {
  return request<TokensResponse>('/api/v1/tokens', { signal })
}

export async function createToken(data: CreateTokenRequest, signal?: AbortSignal): Promise<CreateTokenResponse> {
  return request<CreateTokenResponse>('/api/v1/tokens', { method: 'POST', body: data, signal })
}

export async function revokeToken(name: string, signal?: AbortSignal): Promise<WriteResponse> {
  return request<WriteResponse>(`/api/v1/tokens/${encodeURIComponent(name)}`, { method: 'DELETE', signal })
}

export async function fetchSubscriptions(signal?: AbortSignal): Promise<SubscriptionsResponse> {
  return request<SubscriptionsResponse>('/api/v1/webhooks/subscriptions', { signal })
}

export async function createSubscription(data: CreateSubscriptionRequest, signal?: AbortSignal): Promise<CreateSubscriptionResponse> {
  return request<CreateSubscriptionResponse>('/api/v1/webhooks/subscriptions', { method: 'POST', body: data, signal })
}

export async function deleteSubscription(id: string, signal?: AbortSignal): Promise<WriteResponse> {
  return request<WriteResponse>(`/api/v1/webhooks/subscriptions/${encodeURIComponent(id)}`, { method: 'DELETE', signal })
}

export async function fetchDeliveries(id: string, signal?: AbortSignal): Promise<DeliveriesResponse> {
  const res = await request<DeliveriesResponse>(
    `/api/v1/webhooks/subscriptions/${encodeURIComponent(id)}/deliveries`,
    { signal },
  )
  return { deliveries: res.deliveries ?? [] }
}

export async function resendDelivery(id: string, signal?: AbortSignal): Promise<ResendResponse> {
  return request<ResendResponse>(`/api/v1/webhooks/deliveries/${encodeURIComponent(id)}/resend`, { method: 'POST', signal })
}
