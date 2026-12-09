import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
	login,
	logout,
	fetchMachines,
	fetchMachine,
	fetchProfiles,
	fetchProfile,
	revealValue,
	setProfileVariable,
	unsetProfileVariable,
	deleteProfile,
	applyProfileHosts,
	hostsUnapply,
	hostsAdd,
	hostsRemove,
	hostsSetGroupEnabled,
	removeGrant,
} from './client'
import { ApiError } from './http'

describe('api/client', () => {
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

	// A response whose body is not JSON (a proxy page, an empty 401).
	function mockUnreadableResponse(status: number) {
		vi.mocked(fetch).mockResolvedValueOnce({
			ok: false,
			status,
			statusText: 'Unauthorized',
			json: async () => {
				throw new SyntaxError('Unexpected end of JSON input')
			},
		} as unknown as Response)
	}

	function stubLocation(): { location: Location; restore: () => void } {
		const fakeLocation = { ...window.location, href: '' } as Location
		const spy = vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
		return { location: fakeLocation, restore: () => spy.mockRestore() }
	}

	function lastCall(): { url: string; init: RequestInit } {
		const calls = vi.mocked(fetch).mock.calls
		const [url, init] = calls[calls.length - 1]
		return { url: url as string, init: init as RequestInit }
	}

	// expectWrite checks one state-changing call: URL, method, the CSRF
	// header and the exact JSON body (or no body at all).
	function expectWrite(url: string, method: string, body?: unknown) {
		const call = lastCall()
		expect(call.url).toBe(url)
		expect(call.init.method).toBe(method)
		expect(call.init.headers).toEqual(expect.objectContaining({
			'Content-Type': 'application/json',
			'X-CSRF-Token': 'test-csrf-token',
		}))
		if (body === undefined) {
			expect(call.init.body).toBeUndefined()
		} else {
			expect(JSON.parse(call.init.body as string)).toEqual(body)
		}
	}

	describe('login', () => {
		it('sends POST with credentials and returns csrfToken', async () => {
			mockFetchResponse({ csrfToken: 'abc123' })

			const result = await login({ password: 'pass', totpCode: '123456' })

			expect(result.csrfToken).toBe('abc123')
			expect(fetch).toHaveBeenCalledWith('/api/v1/login', expect.objectContaining({
				method: 'POST',
				headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
			}))
		})

		it('throws the server error on 401 without redirecting', async () => {
			mockFetchResponse({ error: 'invalid credentials' }, 401)

			const fakeLocation = { ...window.location, href: '' } as Location
			const locationSpy = vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)

			await expect(login({ password: 'bad', totpCode: '000000' })).rejects.toThrow('invalid credentials')
			expect(fakeLocation.href).toBe('')
			locationSpy.mockRestore()
		})

		it('does not redirect when the login call fails its TOTP check either', async () => {
			// The hub answers a wrong login code like a wrong password: it
			// never says which part was wrong.
			mockFetchResponse({ error: 'invalid credentials' }, 401)
			const { location, restore } = stubLocation()

			await expect(login({ password: 'pass', totpCode: '000000' })).rejects.toThrow('invalid credentials')
			expect(location.href).toBe('')
			restore()
		})
	})

	describe('logout', () => {
		it('accepts the 204 answer without a body', async () => {
			vi.mocked(fetch).mockResolvedValueOnce({
				ok: true,
				status: 204,
				statusText: 'No Content',
				json: async () => {
					throw new SyntaxError('Unexpected end of JSON input')
				},
			} as unknown as Response)

			await expect(logout()).resolves.toBeUndefined()
			expectWrite('/api/v1/logout', 'POST')
		})
	})

	describe('fetchMachines', () => {
		it('sends GET without CSRF header', async () => {
			mockFetchResponse({ machines: [] })

			await fetchMachines()

			expect(fetch).toHaveBeenCalledWith('/api/v1/machines', expect.objectContaining({
				method: 'GET',
			}))
			const callArgs = vi.mocked(fetch).mock.calls[0][1] as RequestInit
			expect(callArgs.headers).not.toHaveProperty('X-CSRF-Token')
		})
	})

	describe('401 handling', () => {
		it('redirects to /login on 401 outside the login endpoint', async () => {
			mockFetchResponse({ error: 'unauthenticated' }, 401)

			const fakeLocation = { ...window.location, href: '' } as Location
			const locationSpy = vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)

			await expect(fetchMachines()).rejects.toThrow('Unauthorized')
			expect(fakeLocation.href).toBe('/login')
			locationSpy.mockRestore()
		})

		it('treats a 401 with an unreadable body as session loss', async () => {
			mockUnreadableResponse(401)
			const { location, restore } = stubLocation()

			await expect(fetchMachines()).rejects.toThrow('Unauthorized')
			expect(location.href).toBe('/login')
			restore()
		})

		it('keeps the session on a wrong TOTP code (401 "invalid TOTP code"): an error for the dialog, no redirect', async () => {
			mockFetchResponse({ error: 'invalid TOTP code' }, 401)
			const { location, restore } = stubLocation()

			const failure = await revealValue({ profile: 'dev', machine: 'laptop', variable: 'API_KEY', totpCode: '000000' })
				.catch((err: unknown) => err)

			expect(failure).toBeInstanceOf(ApiError)
			expect((failure as ApiError).status).toBe(401)
			expect((failure as ApiError).message).toBe('invalid TOTP code')
			expect(location.href).toBe('')
			restore()
		})

		it('keeps the session on the TOTP lockout (429): no redirect', async () => {
			mockFetchResponse({ error: 'invalid TOTP code' }, 429)
			const { location, restore } = stubLocation()

			const failure = await removeGrant('laptop', 'hosts', '000000').catch((err: unknown) => err)

			expect(failure).toBeInstanceOf(ApiError)
			expect((failure as ApiError).status).toBe(429)
			expect(location.href).toBe('')
			restore()
		})

		it('still redirects when a write loses the session', async () => {
			mockFetchResponse({ error: 'unauthenticated' }, 401)
			const { location, restore } = stubLocation()

			await expect(setProfileVariable('dev', 'laptop', 'API_URL', 'x')).rejects.toThrow('Unauthorized')
			expect(location.href).toBe('/login')
			restore()
		})
	})

	describe('fetchMachine', () => {
		it('encodes machine name in URL', async () => {
			mockFetchResponse({ name: 'my machine', online: true })

			await fetchMachine('my machine')

			expect(fetch).toHaveBeenCalledWith('/api/v1/machines/my%20machine', expect.anything())
		})
	})

	describe('fetchProfiles', () => {
		it('returns profiles array', async () => {
			mockFetchResponse({ profiles: [{ name: 'dev', machine: 'laptop', varNames: ['A'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false }] })

			const result = await fetchProfiles()

			expect(result.profiles).toHaveLength(1)
		})
	})

	describe('fetchProfile', () => {
		it('encodes profile name in URL', async () => {
			mockFetchResponse({ name: 'dev', instances: [] })

			await fetchProfile('dev')

			expect(fetch).toHaveBeenCalledWith('/api/v1/profiles/dev', expect.anything())
		})
	})

	describe('revealValue', () => {
		it('sends POST with CSRF token', async () => {
			mockFetchResponse({ value: 'secret' })

			const result = await revealValue({ profile: 'dev', machine: 'laptop', variable: 'API_KEY', totpCode: '123456' })

			expect(result.value).toBe('secret')
			expect(fetch).toHaveBeenCalledWith('/api/v1/profiles/dev/reveal', expect.objectContaining({
				method: 'POST',
				headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
			}))
		})

		it('sends exactly the three fields the hub accepts: the profile stays in the path', async () => {
			mockFetchResponse({ value: 'secret' })

			await revealValue({ profile: 'dev env', machine: 'laptop', variable: 'API_KEY', totpCode: '123456' })

			expectWrite('/api/v1/profiles/dev%20env/reveal', 'POST', {
				machine: 'laptop',
				variable: 'API_KEY',
				totpCode: '123456',
			})
			const sent = JSON.parse(lastCall().init.body as string) as Record<string, unknown>
			expect(Object.keys(sent).sort()).toEqual(['machine', 'totpCode', 'variable'])
		})
	})

	describe('profile writes', () => {
		it('setProfileVariable POSTs variable and value to the machine profile path', async () => {
			mockFetchResponse({ ok: true })

			await setProfileVariable('dev', 'my laptop', 'API_URL', 'https://x')

			expectWrite('/api/v1/machines/my%20laptop/profiles/dev/set', 'POST', { variable: 'API_URL', value: 'https://x' })
		})

		it('unsetProfileVariable POSTs the variable name only', async () => {
			mockFetchResponse({ ok: true })

			await unsetProfileVariable('dev', 'laptop', 'API_URL')

			expectWrite('/api/v1/machines/laptop/profiles/dev/unset', 'POST', { variable: 'API_URL' })
		})

		it('deleteProfile sends DELETE without a body', async () => {
			mockFetchResponse({ ok: true })

			await deleteProfile('dev', 'laptop')

			expectWrite('/api/v1/machines/laptop/profiles/dev', 'DELETE')
		})
	})

	describe('hosts writes', () => {
		it('applyProfileHosts POSTs the TOTP code and the dry-run flag', async () => {
			mockFetchResponse({ ok: true, hosts: { path: '/etc/hosts', changed: true } })

			await applyProfileHosts('dev', 'laptop', '123456', false)

			expectWrite('/api/v1/machines/laptop/profiles/dev/apply', 'POST', { totpCode: '123456', dryRun: false })
		})

		it('hostsUnapply POSTs to the machine hosts apply path', async () => {
			mockFetchResponse({ ok: true })

			await hostsUnapply('laptop', '', true)

			expectWrite('/api/v1/machines/laptop/hosts/apply', 'POST', { totpCode: '', dryRun: true })
		})

		it('hostsAdd POSTs the entry', async () => {
			mockFetchResponse({ ok: true })

			await hostsAdd('laptop', { ip: '10.0.0.5', hostnames: ['api.local', 'db.local'], group: 'dev' })

			expectWrite('/api/v1/machines/laptop/hosts', 'POST', { ip: '10.0.0.5', hostnames: ['api.local', 'db.local'], group: 'dev' })
		})

		it('hostsRemove sends DELETE with the group and dry-run flag in the body', async () => {
			mockFetchResponse({ ok: true })

			await hostsRemove('laptop', 'api.local', 'dev', false)

			expectWrite('/api/v1/machines/laptop/hosts/api.local', 'DELETE', { group: 'dev', dryRun: false })
		})

		it('hostsSetGroupEnabled POSTs enable and dry-run', async () => {
			mockFetchResponse({ ok: true })

			await hostsSetGroupEnabled('laptop', 'dev', false, false)

			expectWrite('/api/v1/machines/laptop/hosts/dev/enabled', 'POST', { enable: false, dryRun: false })
		})
	})

	describe('removeGrant', () => {
		it('sends DELETE with the TOTP code in the body', async () => {
			mockFetchResponse({ ok: true })

			await removeGrant('laptop', 'hosts', '123456')

			expectWrite('/api/v1/machines/laptop/grants/hosts', 'DELETE', { totpCode: '123456' })
		})
	})

	it('surfaces the server error message of a failed write', async () => {
		mockFetchResponse({ error: 'agent is offline' }, 409)

		await expect(unsetProfileVariable('dev', 'laptop', 'API_URL')).rejects.toThrow('agent is offline')
	})
})
