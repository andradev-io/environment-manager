import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { useDeliveries, useTokens } from './usePhaseD'
import type { Delivery } from '../api/phaseD'

function jsonResponse(body: unknown, status = 200): Response {
	return {
		ok: status >= 200 && status < 300,
		status,
		statusText: status === 200 ? 'OK' : 'Error',
		json: async () => body,
	} as Response
}

const first: Delivery = { id: 'dl-aaaaaaaaaaaa', subscription: 'sub-1', event: 'machine.online', attempt: 1, status: 'delivered', httpStatus: 204, ts: '2026-12-06T09:00:00Z' }
const second: Delivery = { id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 1, status: 'failed', httpStatus: 500, ts: '2026-12-06T09:10:00Z', error: 'HTTP 500' }

describe('hooks/usePhaseD', () => {
	beforeEach(() => {
		vi.stubGlobal('fetch', vi.fn())
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('useDeliveries loads the records, then refetches on refresh', async () => {
		vi.mocked(fetch)
			.mockResolvedValueOnce(jsonResponse({ deliveries: [first] }))
			.mockResolvedValueOnce(jsonResponse({ deliveries: [second, first] }))

		const { result } = renderHook(() => useDeliveries('sub-1'))
		expect(result.current.loading).toBe(true)

		await waitFor(() => {
			expect(result.current.loading).toBe(false)
		})
		expect(result.current.deliveries).toEqual([first])
		expect(vi.mocked(fetch).mock.calls[0][0]).toBe('/api/v1/webhooks/subscriptions/sub-1/deliveries')

		act(() => {
			result.current.refresh()
		})
		// The old rows stay on screen while the new list loads.
		expect(result.current.fetching).toBe(true)
		expect(result.current.deliveries).toEqual([first])

		await waitFor(() => {
			expect(result.current.deliveries).toEqual([second, first])
		})
		expect(result.current.fetching).toBe(false)
		expect(fetch).toHaveBeenCalledTimes(2)
	})

	it('useDeliveries fetches nothing without a subscription', async () => {
		const { result } = renderHook(() => useDeliveries(null))

		await waitFor(() => {
			expect(result.current.fetching).toBe(false)
		})
		expect(result.current.loading).toBe(false)
		expect(result.current.deliveries).toEqual([])
		expect(fetch).not.toHaveBeenCalled()
	})

	it('useTokens keeps the loaded list and reports the error when a refresh fails', async () => {
		const tokens = [{ name: 'ci', prefix: 'envmgr_ab12cd34', scopes: ['read'], createdAt: '2026-12-01T10:00:00Z', expiresAt: '2027-01-01T00:00:00Z' }]
		vi.mocked(fetch)
			.mockResolvedValueOnce(jsonResponse({ tokens }))
			// The hub answers a failed token list read as 500 "internal error".
			.mockResolvedValueOnce(jsonResponse({ error: 'internal error' }, 500))

		const { result } = renderHook(() => useTokens())
		await waitFor(() => {
			expect(result.current.tokens).toEqual(tokens)
		})

		act(() => {
			result.current.refresh()
		})
		await waitFor(() => {
			expect(result.current.error).toBe('internal error')
		})
		expect(result.current.tokens).toEqual(tokens)
		expect(result.current.loading).toBe(false)
	})

	it('aborts the request when the component unmounts', async () => {
		vi.mocked(fetch).mockReturnValueOnce(new Promise<Response>(() => {}))

		const { unmount } = renderHook(() => useTokens())
		await waitFor(() => {
			expect(fetch).toHaveBeenCalledTimes(1)
		})
		const signal = (vi.mocked(fetch).mock.calls[0][1] as RequestInit).signal

		expect(signal?.aborted).toBe(false)
		unmount()
		expect(signal?.aborted).toBe(true)
	})
})
