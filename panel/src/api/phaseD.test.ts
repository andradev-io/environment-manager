import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
	fetchTokens,
	createToken,
	revokeToken,
	fetchSubscriptions,
	createSubscription,
	deleteSubscription,
	fetchDeliveries,
	resendDelivery,
} from './phaseD'
import { ApiError } from './http'

describe('api/phaseD', () => {
	let originalCookie: string

	beforeEach(() => {
		originalCookie = document.cookie
		document.cookie = 'envmgr_csrf=test-csrf-token; path=/'
		vi.stubGlobal('fetch', vi.fn())
	})

	afterEach(() => {
		document.cookie = originalCookie
		vi.restoreAllMocks()
	})

	function mockFetchResponse(body: unknown, status = 200) {
		vi.mocked(fetch).mockResolvedValueOnce({
			ok: status >= 200 && status < 300,
			status,
			statusText: status === 200 ? 'OK' : 'Error',
			json: async () => body,
		} as Response)
	}

	function lastCall(): { url: string; init: RequestInit } {
		const calls = vi.mocked(fetch).mock.calls
		const [url, init] = calls[calls.length - 1]
		return { url: url as string, init: init as RequestInit }
	}

	function expectRead(url: string) {
		const call = lastCall()
		expect(call.url).toBe(url)
		expect(call.init.method).toBe('GET')
		expect(call.init.headers).not.toHaveProperty('X-CSRF-Token')
	}

	function expectWrite(url: string, method: string, body?: unknown) {
		const call = lastCall()
		expect(call.url).toBe(url)
		expect(call.init.method).toBe(method)
		expect(call.init.headers).toEqual(expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }))
		if (body === undefined) {
			expect(call.init.body).toBeUndefined()
		} else {
			expect(JSON.parse(call.init.body as string)).toEqual(body)
		}
	}

	describe('tokens', () => {
		it('fetchTokens GETs the wrapped list', async () => {
			mockFetchResponse({
				tokens: [{ name: 'ci', prefix: 'envmgr_ab12cd34', scopes: ['read'], createdAt: '2026-12-01T10:00:00Z', expiresAt: '2027-01-01T00:00:00Z' }],
			})

			const res = await fetchTokens()

			expectRead('/api/v1/tokens')
			expect(res.tokens).toHaveLength(1)
			expect(res.tokens[0].lastUsedAt).toBeUndefined()
		})

		it('createToken POSTs name, scopes, expiry and the TOTP code', async () => {
			mockFetchResponse({
				token: 'envmgr_' + 'c'.repeat(64),
				info: { name: 'ci', prefix: 'envmgr_cccccccc', scopes: ['read'], createdAt: '2026-12-09T10:00:00Z', expiresAt: '2027-01-08T10:00:00Z' },
			}, 201)

			const res = await createToken({ name: 'ci', scopes: ['read'], expires: '30d', totp: '123456' })

			expectWrite('/api/v1/tokens', 'POST', { name: 'ci', scopes: ['read'], expires: '30d', totp: '123456' })
			expect(res.token).toBe('envmgr_' + 'c'.repeat(64))
			expect(res.info.prefix).toBe('envmgr_cccccccc')
		})

		it('createToken keeps the session on a wrong TOTP code', async () => {
			mockFetchResponse({ error: 'invalid TOTP code' }, 401)
			const fakeLocation = { ...window.location, href: '' } as Location
			const locationSpy = vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)

			const failure = await createToken({ name: 'ci', scopes: ['read'], expires: '30d', totp: '000000' })
				.catch((err: unknown) => err)

			expect(failure).toBeInstanceOf(ApiError)
			expect((failure as ApiError).status).toBe(401)
			expect((failure as ApiError).message).toBe('invalid TOTP code')
			expect(fakeLocation.href).toBe('')
			locationSpy.mockRestore()
		})

		it('createToken surfaces a duplicate name (409)', async () => {
			mockFetchResponse({ error: 'a token named "ci" already exists' }, 409)

			await expect(createToken({ name: 'ci', scopes: ['read'], expires: '30d', totp: '123456' }))
				.rejects.toThrow('a token named "ci" already exists')
		})

		it('revokeToken sends DELETE to the encoded name', async () => {
			mockFetchResponse({ ok: true })

			await revokeToken('ci.token')

			expectWrite('/api/v1/tokens/ci.token', 'DELETE')
		})
	})

	describe('webhooks', () => {
		it('fetchSubscriptions GETs the wrapped list', async () => {
			mockFetchResponse({ subscriptions: [] })

			const res = await fetchSubscriptions()

			expectRead('/api/v1/webhooks/subscriptions')
			expect(res.subscriptions).toEqual([])
		})

		it('createSubscription POSTs name, url and events and returns the secret once', async () => {
			mockFetchResponse({
				subscription: { id: 'sub-1', name: 'ci', url: 'https://ci.example.com/hook', events: ['machine.online'], createdAt: '2026-12-09T10:00:00Z', hasSecret: true },
				secret: 'whsec_test',
			}, 201)

			const res = await createSubscription({ name: 'ci', url: 'https://ci.example.com/hook', events: ['machine.online'] })

			expectWrite('/api/v1/webhooks/subscriptions', 'POST', { name: 'ci', url: 'https://ci.example.com/hook', events: ['machine.online'] })
			expect(res.secret).toBe('whsec_test')
		})

		it('createSubscription surfaces a refused URL', async () => {
			mockFetchResponse({ error: 'webhooks: url must be https (plain http only to loopback hosts)' }, 400)

			await expect(createSubscription({ name: 'ci', url: 'http://ci.example.com', events: ['machine.online'] }))
				.rejects.toThrow('webhooks: url must be https (plain http only to loopback hosts)')
		})

		it('deleteSubscription sends DELETE to the encoded id', async () => {
			mockFetchResponse({ ok: true })

			await deleteSubscription('sub-1')

			expectWrite('/api/v1/webhooks/subscriptions/sub-1', 'DELETE')
		})

		it('fetchDeliveries GETs the attempt records and reads null as none', async () => {
			mockFetchResponse({ deliveries: null })

			const res = await fetchDeliveries('sub-1')

			expectRead('/api/v1/webhooks/subscriptions/sub-1/deliveries')
			expect(res.deliveries).toEqual([])
		})

		it('resendDelivery POSTs without a body and returns the queued delivery id (202)', async () => {
			mockFetchResponse({ deliveryId: 'dl-0a1b2c3d4e5f' }, 202)

			const res = await resendDelivery('dl-aaaaaaaaaaaa')

			expectWrite('/api/v1/webhooks/deliveries/dl-aaaaaaaaaaaa/resend', 'POST')
			expect(res.deliveryId).toBe('dl-0a1b2c3d4e5f')
		})

		it('resendDelivery surfaces webhook delivery that is not running (503)', async () => {
			mockFetchResponse({ error: 'webhook delivery is not running' }, 503)

			await expect(resendDelivery('dl-aaaaaaaaaaaa')).rejects.toThrow('webhook delivery is not running')
		})
	})
})
