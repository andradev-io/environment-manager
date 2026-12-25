import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { ApiError, request } from './http'

describe('api/http ApiError code and body', () => {
	beforeEach(() => {
		vi.stubGlobal('fetch', vi.fn())
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	function mockFetchResponse(status: number, json: () => Promise<unknown>, statusText = 'Error') {
		vi.mocked(fetch).mockResolvedValueOnce({ ok: status >= 200 && status < 300, status, statusText, json } as Response)
	}

	async function failureOf(path = '/api/v1/machines/devbox/dotfiles/status'): Promise<ApiError> {
		const err = await request(path, { method: 'POST', body: {} }).catch((e: unknown) => e)
		expect(err).toBeInstanceOf(ApiError)
		return err as ApiError
	}

	it('keeps the code and the whole body of a coded answer', async () => {
		const body = { error: 'the plan changed; review the new plan', code: 'plan_changed', plan: { planId: 'x' } }
		mockFetchResponse(409, async () => body)

		const err = await failureOf()

		expect(err.status).toBe(409)
		expect(err.message).toBe('the plan changed; review the new plan')
		expect(err.code).toBe('plan_changed')
		expect(err.body).toEqual(body)
	})

	it('leaves code undefined for an answer without one, but keeps the body', async () => {
		mockFetchResponse(400, async () => ({ error: 'invalid machine name' }))

		const err = await failureOf()

		expect(err.message).toBe('invalid machine name')
		expect(err.code).toBeUndefined()
		expect(err.body).toEqual({ error: 'invalid machine name' })
	})

	it('ignores a code that is not a non-empty string', async () => {
		mockFetchResponse(409, async () => ({ error: 'x', code: 42 }))
		expect((await failureOf()).code).toBeUndefined()

		mockFetchResponse(409, async () => ({ error: 'x', code: '' }))
		expect((await failureOf()).code).toBeUndefined()
	})

	it('has neither code nor body for an answer that is not a JSON object', async () => {
		mockFetchResponse(502, async () => {
			throw new SyntaxError('Unexpected token <')
		}, 'Bad Gateway')
		let err = await failureOf()
		expect(err.message).toBe('Bad Gateway')
		expect(err.code).toBeUndefined()
		expect(err.body).toBeUndefined()

		mockFetchResponse(500, async () => ['error', 'code'])
		err = await failureOf()
		expect(err.code).toBeUndefined()
		expect(err.body).toBeUndefined()
	})

	it('still treats a lost session as a redirect, with no code or body', async () => {
		const fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
		mockFetchResponse(401, async () => ({ error: 'unauthenticated', code: 'whatever' }))

		const err = await failureOf()

		expect(err.message).toBe('Unauthorized')
		expect(err.code).toBeUndefined()
		expect(err.body).toBeUndefined()
		expect(fakeLocation.href).toBe('/login')
	})

	it('dispatches envmgr:setup-required on a 503 setup_required and still throws', async () => {
		const heard = vi.fn()
		window.addEventListener('envmgr:setup-required', heard)
		const fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
		try {
			mockFetchResponse(503, async () => ({ error: 'admin setup required', code: 'setup_required' }))
			const err = await failureOf('/api/v1/machines')
			expect(err.status).toBe(503)
			expect(err.code).toBe('setup_required')
			expect(heard).toHaveBeenCalledTimes(1)
			expect(fakeLocation.href).toBe('')

			// Another 503, or the code on another status, dispatches nothing.
			mockFetchResponse(503, async () => ({ error: 'unavailable', code: 'hub_unavailable' }))
			await failureOf('/api/v1/machines')
			mockFetchResponse(409, async () => ({ error: 'x', code: 'setup_required' }))
			await failureOf('/api/v1/machines')
			expect(heard).toHaveBeenCalledTimes(1)
		} finally {
			window.removeEventListener('envmgr:setup-required', heard)
		}
	})

	it('keeps the session on a failed TOTP re-check and passes its body along', async () => {
		const fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
		mockFetchResponse(401, async () => ({ error: 'invalid TOTP code' }))

		const err = await failureOf('/api/v1/machines/devbox/dotfiles/link')

		expect(err.status).toBe(401)
		expect(err.message).toBe('invalid TOTP code')
		expect(fakeLocation.href).toBe('')
	})
})
