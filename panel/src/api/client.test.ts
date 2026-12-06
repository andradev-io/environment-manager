import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { login, fetchMachines, fetchMachine, fetchProfiles, fetchProfile, revealValue } from './client'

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

		it('throws on 401', async () => {
			mockFetchResponse({ error: 'invalid credentials' }, 401)

			// Mock window.location.href to prevent actual redirect
			const locationSpy = vi.spyOn(window, 'location', 'get').mockReturnValue({
				...window.location,
				href: '',
			} as Location)

			await expect(login({ password: 'bad', totpCode: '000000' })).rejects.toThrow()
			locationSpy.mockRestore()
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

			const result = await revealValue({ machine: 'laptop', variable: 'API_KEY', totpCode: '123456' })

			expect(result.value).toBe('secret')
			expect(fetch).toHaveBeenCalledWith('/api/v1/profiles/API_KEY/reveal', expect.objectContaining({
				method: 'POST',
				headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
			}))
		})
	})
})