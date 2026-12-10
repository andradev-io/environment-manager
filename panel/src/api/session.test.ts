import { describe, it, expect, vi, afterEach } from 'vitest'
import { getSession } from './client'
import { SESSION_PATH } from './session'
import { jsonResponse, routeFetch } from '../test-utils/fetchRoutes'

describe('getSession', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	it('asks GET /api/v1/session with the session cookie and no CSRF header', async () => {
		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ authenticated: true }) })

		expect(await getSession()).toBe('authenticated')
		const [url, init] = vi.mocked(fetch).mock.calls[0]
		expect(url).toBe('/api/v1/session')
		expect(init).toEqual(expect.objectContaining({ method: 'GET', credentials: 'same-origin' }))
		expect(init?.headers).not.toHaveProperty('X-CSRF-Token')
	})

	it('reads a 401 as no session without sending the page to /login', async () => {
		// A redirect here would loop: /login probes again when it loads.
		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'unauthenticated' }, 401) })
		const fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)

		expect(await getSession()).toBe('unauthenticated')
		expect(fakeLocation.href).toBe('')
	})

	it('never throws: a network error, a 5xx or an unexpected body is unreachable', async () => {
		routeFetch({ [`GET ${SESSION_PATH}`]: () => Promise.reject(new TypeError('Failed to fetch')) })
		expect(await getSession()).toBe('unreachable')

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'internal error' }, 500) })
		expect(await getSession()).toBe('unreachable')

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ authenticated: 'yes' }) })
		expect(await getSession()).toBe('unreachable')
	})
})
