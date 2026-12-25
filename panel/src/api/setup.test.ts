import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { ApiError, request } from './http'
import {
  SetupApiError,
  cancelSetup,
  finishSetup,
  getSetupStatus,
  getSetupTotp,
  newSetupCodes,
  setupAccount,
  startSetup,
  verifySetup,
} from './setup'
import { jsonResponse, routeFetch } from '../test-utils/fetchRoutes'

function setCookie(name: string, value: string) {
	document.cookie = `${name}=${encodeURIComponent(value)}; path=/`
}

function clearCookie(name: string) {
	document.cookie = `${name}=; path=/; expires=Thu, 01 Jan 1970 00:00:00 GMT`
}

function headerOf(call: number, name: string): string | undefined {
	const init = vi.mocked(fetch).mock.calls[call][1]
	return (init?.headers as Record<string, string> | undefined)?.[name]
}

function withRetryAfter(response: Response, seconds: string): Response {
	return { ...response, headers: new Headers({ 'Retry-After': seconds }) } as Response
}

describe('api/setup', () => {
	let fakeLocation: Location

	beforeEach(() => {
		setCookie('envmgr_csrf', 'login-token')
		setCookie('envmgr_setup_csrf', 'setup-token')
		fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
	})

	afterEach(() => {
		clearCookie('envmgr_csrf')
		clearCookie('envmgr_setup_csrf')
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	it('sends X-CSRF-Token from envmgr_setup_csrf on every POST but start, never the login token', async () => {
		routeFetch({
			'POST /api/v1/setup/start': () => jsonResponse({ stage: 'account', csrfToken: 'setup-token', sessionExpiresAt: 'x' }),
			'POST /api/v1/setup/account': () => jsonResponse({ stage: 'verify' }),
			'POST /api/v1/setup/verify': () => jsonResponse({ stage: 'codes', recoveryCodes: [] }),
			'POST /api/v1/setup/codes': () => jsonResponse({ stage: 'codes', recoveryCodes: [] }),
			'POST /api/v1/setup/finish': () => jsonResponse({ username: 'vini' }),
			'POST /api/v1/setup/cancel': () => jsonResponse({ stage: 'code' }),
		})

		await startSetup('abcd')
		await setupAccount('vini', 'a long password')
		await verifySetup('123456')
		await newSetupCodes()
		await finishSetup()
		await cancelSetup()

		expect(headerOf(0, 'X-CSRF-Token')).toBeUndefined()
		for (const call of [1, 2, 3, 4, 5]) {
			expect(headerOf(call, 'X-CSRF-Token')).toBe('setup-token')
		}
		for (const [, init] of vi.mocked(fetch).mock.calls) {
			expect(init?.headers).toEqual(expect.objectContaining({ 'Content-Type': 'application/json' }))
			expect(init?.credentials).toBe('same-origin')
		}
	})

	it('sends the bodies of 15.4', async () => {
		routeFetch({
			'POST /api/v1/setup/start': () => jsonResponse({}),
			'POST /api/v1/setup/account': () => jsonResponse({}),
			'POST /api/v1/setup/verify': () => jsonResponse({}),
			'POST /api/v1/setup/codes': () => jsonResponse({}),
			'POST /api/v1/setup/finish': () => jsonResponse({}),
			'POST /api/v1/setup/cancel': () => jsonResponse({}),
		})

		await startSetup('abcd-efgh')
		await setupAccount('vini', 'pw')
		await verifySetup('123456')
		await newSetupCodes()
		await finishSetup()
		await cancelSetup()

		const bodies = vi.mocked(fetch).mock.calls.map(([, init]) => JSON.parse(init?.body as string))
		expect(bodies).toEqual([
			{ code: 'abcd-efgh' },
			{ username: 'vini', password: 'pw' },
			{ totpCode: '123456' },
			{},
			{ savedRecoveryCodes: true },
			{},
		])
	})

	it('reads the status and the TOTP view with GET and no CSRF header', async () => {
		routeFetch({
			'GET /api/v1/setup': () => jsonResponse({ state: 'open', stage: 'code' }),
			'GET /api/v1/setup/totp': () => jsonResponse({ stage: 'verify' }),
		})

		expect(await getSetupStatus()).toEqual({ state: 'open', stage: 'code' })
		await getSetupTotp()
		expect(headerOf(0, 'X-CSRF-Token')).toBeUndefined()
		expect(headerOf(1, 'X-CSRF-Token')).toBeUndefined()
	})

	it.each([
		['a wrong setup code', 'POST /api/v1/setup/start', () => startSetup('nope'), { error: 'invalid setup code' }],
		['a wrong TOTP code', 'POST /api/v1/setup/verify', () => verifySetup('000000'), { error: 'invalid TOTP code' }],
		['an ended session', 'POST /api/v1/setup/account', () => setupAccount('a', 'b'), { error: 'this setup session ended; enter the setup code again', code: 'setup_session' }],
	] as Array<[string, string, () => Promise<unknown>, Record<string, string>]>)('never navigates on a 401 for %s and throws an ApiError', async (_what, route, call, body) => {
		routeFetch({ [route]: () => jsonResponse(body, 401) })

		const err = await call().catch((e: unknown) => e)

		expect(err).toBeInstanceOf(ApiError)
		expect((err as ApiError).status).toBe(401)
		expect((err as ApiError).message).toBe(body.error)
		expect((err as ApiError).code).toBe(body.code)
		expect(fakeLocation.href).toBe('')
	})

	it('keeps the Retry-After seconds of a 429', async () => {
		routeFetch({ 'POST /api/v1/setup/start': () => withRetryAfter(jsonResponse({ error: 'too many wrong setup codes' }, 429), '840') })

		const err = await startSetup('x').catch((e: unknown) => e)

		expect(err).toBeInstanceOf(SetupApiError)
		expect((err as SetupApiError).retryAfter).toBe(840)
	})

	it('never dispatches the setup-required event or reads the login cookie path', async () => {
		const heard = vi.fn()
		window.addEventListener('envmgr:setup-required', heard)
		routeFetch({ 'POST /api/v1/setup/finish': () => jsonResponse({ error: 'busy', code: 'setup_busy' }, 503) })

		const err = await finishSetup().catch((e: unknown) => e)

		window.removeEventListener('envmgr:setup-required', heard)
		expect((err as ApiError).code).toBe('setup_busy')
		expect(heard).not.toHaveBeenCalled()
	})

	it('leaves http.ts unchanged: another route still sends the login token and a 401 still loads /login', async () => {
		routeFetch({ 'POST /api/v1/machines/m/profiles/p/set': () => jsonResponse({ error: 'unauthenticated' }, 401) })

		await request('/api/v1/machines/m/profiles/p/set', { method: 'POST', body: {} }).catch(() => undefined)

		expect(headerOf(0, 'X-CSRF-Token')).toBe('login-token')
		expect(fakeLocation.href).toBe('/login')
	})
})
