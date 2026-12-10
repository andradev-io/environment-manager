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

		expect(await getSession()).toEqual({ result: 'authenticated' })
		const [url, init] = vi.mocked(fetch).mock.calls[0]
		expect(url).toBe('/api/v1/session')
		expect(init).toEqual(expect.objectContaining({ method: 'GET', credentials: 'same-origin' }))
		expect(init?.headers).not.toHaveProperty('X-CSRF-Token')
	})

	it('passes the username of the session along', async () => {
		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ authenticated: true, username: 'vini' }) })
		expect(await getSession()).toEqual({ result: 'authenticated', username: 'vini' })

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ authenticated: true, username: '' }) })
		expect((await getSession()).username).toBeUndefined()

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ authenticated: true, username: 7 }) })
		expect((await getSession()).username).toBeUndefined()
	})

	it('reads a 401 as no session without sending the page to /login', async () => {
		// A redirect here would loop: /login probes again when it loads.
		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'unauthenticated' }, 401) })
		const fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)

		expect(await getSession()).toEqual({ result: 'unauthenticated' })
		expect(fakeLocation.href).toBe('')
	})

	it('maps a 503 setup_required to setup_required, and any other 503 to unreachable', async () => {
		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'admin setup required', code: 'setup_required' }, 503) })
		expect(await getSession()).toEqual({ result: 'setup_required' })

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'unavailable', code: 'hub_unavailable' }, 503) })
		expect(await getSession()).toEqual({ result: 'unreachable' })

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'unavailable' }, 503) })
		expect(await getSession()).toEqual({ result: 'unreachable' })

		// setup_required counts only on a 503.
		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'x', code: 'setup_required' }, 500) })
		expect(await getSession()).toEqual({ result: 'unreachable' })
	})

	it('never throws: a network error, a 5xx or an unexpected body is unreachable', async () => {
		routeFetch({ [`GET ${SESSION_PATH}`]: () => Promise.reject(new TypeError('Failed to fetch')) })
		expect(await getSession()).toEqual({ result: 'unreachable' })

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ error: 'internal error' }, 500) })
		expect(await getSession()).toEqual({ result: 'unreachable' })

		routeFetch({ [`GET ${SESSION_PATH}`]: () => jsonResponse({ authenticated: 'yes' }) })
		expect(await getSession()).toEqual({ result: 'unreachable' })

		routeFetch({ [`GET ${SESSION_PATH}`]: () => ({ ok: false, status: 503, statusText: 'x', json: async () => { throw new SyntaxError('no json') } }) as unknown as Response })
		expect(await getSession()).toEqual({ result: 'unreachable' })
	})
})
