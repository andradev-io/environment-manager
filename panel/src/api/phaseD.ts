// Phase D endpoints (API tokens, webhook subscriptions, delivery log).
// Self-contained on purpose, mirroring phasec.ts: same-origin fetch, CSRF
// cookie envmgr_csrf read and sent as X-CSRF-Token on non-GET, 401 redirect
// to /login, error body {error: "..."} surfaced as a thrown Error(message).

import type { WriteResponse } from './types'

export interface TokenInfo {
  name: string
  prefix: string
  scopes: string[]
  createdAt: string
  expiresAt: string
  lastUsedAt: string
}

export interface TokensResponse {
  tokens: TokenInfo[]
}

export interface CreateTokenRequest {
  name: string
  scopes: string[]
  expires: string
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

export interface Delivery {
  id: string
  subscription: string
  event: string
  attempt: number
  status: string
  httpStatus: number
  nextRetryAt: string
  ts: string
}

export interface DeliveriesResponse {
  deliveries: Delivery[]
}

export interface ResendResponse {
  ok: boolean
  delivery: Delivery
}

function getCsrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)envmgr_csrf=([^;]*)/)
  return match ? decodeURIComponent(match[1]) : ''
}

async function handleResponse<T>(response: Response): Promise<T> {
  if (response.status === 401) {
    window.location.href = '/login'
    throw new Error('Unauthorized')
  }

  if (!response.ok) {
    const body = await response.json().catch(() => ({ error: response.statusText })) as { error?: string }
    throw new Error(body.error || response.statusText)
  }

  return response.json() as Promise<T>
}

function buildHeaders(method: string): HeadersInit {
  const headers: HeadersInit = {
    'Content-Type': 'application/json',
  }

  if (method !== 'GET' && method !== 'HEAD') {
    const token = getCsrfToken()
    if (token) {
      headers['X-CSRF-Token'] = token
    }
  }

  return headers
}

async function request<T>(
  path: string,
  method: string,
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const response = await fetch(path, {
    method,
    headers: buildHeaders(method),
    signal,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })

  return handleResponse<T>(response)
}

export async function fetchTokens(signal?: AbortSignal): Promise<TokensResponse> {
  return request<TokensResponse>('/api/v1/tokens', 'GET', undefined, signal)
}

export async function createToken(data: CreateTokenRequest, signal?: AbortSignal): Promise<CreateTokenResponse> {
  return request<CreateTokenResponse>('/api/v1/tokens', 'POST', data, signal)
}

export async function revokeToken(name: string, signal?: AbortSignal): Promise<WriteResponse> {
  return request<WriteResponse>(`/api/v1/tokens/${encodeURIComponent(name)}`, 'DELETE', undefined, signal)
}

export async function fetchSubscriptions(signal?: AbortSignal): Promise<SubscriptionsResponse> {
  return request<SubscriptionsResponse>('/api/v1/webhooks/subscriptions', 'GET', undefined, signal)
}

export async function createSubscription(data: CreateSubscriptionRequest, signal?: AbortSignal): Promise<CreateSubscriptionResponse> {
  return request<CreateSubscriptionResponse>('/api/v1/webhooks/subscriptions', 'POST', data, signal)
}

export async function deleteSubscription(id: string, signal?: AbortSignal): Promise<WriteResponse> {
  return request<WriteResponse>(`/api/v1/webhooks/subscriptions/${encodeURIComponent(id)}`, 'DELETE', undefined, signal)
}

export async function fetchDeliveries(id: string, signal?: AbortSignal): Promise<DeliveriesResponse> {
  return request<DeliveriesResponse>(`/api/v1/webhooks/subscriptions/${encodeURIComponent(id)}/deliveries`, 'GET', undefined, signal)
}

export async function resendDelivery(id: string, signal?: AbortSignal): Promise<ResendResponse> {
  return request<ResendResponse>(`/api/v1/webhooks/deliveries/${encodeURIComponent(id)}/resend`, 'POST', undefined, signal)
}
