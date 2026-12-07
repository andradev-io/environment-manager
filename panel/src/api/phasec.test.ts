import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  fetchAudit,
  fetchAuditRaw,
  fetchTags,
  setTags,
  fanoutUse,
  putTemplate,
  deleteTemplate,
  pushTemplate,
} from './phasec'

describe('api/phasec', () => {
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
			text: async () => JSON.stringify(body),
		} as Response)
	}

	it('fetchAudit passes the limit in the query string without a CSRF header', async () => {
		// The backend wraps the list: {"entries": [...]}.
		mockFetchResponse({ entries: [{ ts: '2026-12-07T10:00:00Z', who: 'admin', machine: 'laptop', op: 'profiles.set', result: 'ok' }] })

		const result = await fetchAudit(200)

		expect(result).toHaveLength(1)
		expect(fetch).toHaveBeenCalledWith('/api/v1/audit?limit=200', expect.objectContaining({ method: 'GET' }))
		const callArgs = vi.mocked(fetch).mock.calls[0][1] as RequestInit
		expect(callArgs.headers).not.toHaveProperty('X-CSRF-Token')
	})

	it('fetchAuditRaw returns the raw body text', async () => {
		mockFetchResponse([{ result: 'ok' }])

		const text = await fetchAuditRaw(50)

		expect(text).toContain('ok')
		expect(fetch).toHaveBeenCalledWith('/api/v1/audit?limit=50', expect.anything())
	})

	it('fetchTags GETs the tags map', async () => {
		mockFetchResponse({ tags: { laptop: ['work'] } })

		const res = await fetchTags()

		expect(res.tags.laptop).toEqual(['work'])
		expect(fetch).toHaveBeenCalledWith('/api/v1/tags', expect.objectContaining({ method: 'GET' }))
	})

	it('setTags sends POST with the CSRF header and the body', async () => {
		mockFetchResponse({ ok: true })

		await setTags('laptop', ['work'])

		expect(fetch).toHaveBeenCalledWith('/api/v1/tags', expect.objectContaining({
			method: 'POST',
			body: JSON.stringify({ machine: 'laptop', tags: ['work'] }),
			headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
		}))
	})

	it('fanoutUse posts to /api/v1/fanout/use with the CSRF header', async () => {
		mockFetchResponse({ results: [{ machine: 'laptop', ok: true }] })

		await fanoutUse({ tags: ['work'], profile: 'dev', variable: 'K', value: 'V' })

		expect(fetch).toHaveBeenCalledWith('/api/v1/fanout/use', expect.objectContaining({
			method: 'POST',
			body: JSON.stringify({ tags: ['work'], profile: 'dev', variable: 'K', value: 'V' }),
			headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
		}))
	})

	it('putTemplate PUTs the vars to the encoded template name', async () => {
		mockFetchResponse({ ok: true })

		await putTemplate('dev template', { API_URL: 'https://x' })

		expect(fetch).toHaveBeenCalledWith('/api/v1/templates/dev%20template', expect.objectContaining({
			method: 'PUT',
			body: JSON.stringify({ vars: { API_URL: 'https://x' } }),
			headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
		}))
	})

	it('deleteTemplate sends DELETE with the CSRF header', async () => {
		mockFetchResponse({ ok: true })

		await deleteTemplate('dev')

		expect(fetch).toHaveBeenCalledWith('/api/v1/templates/dev', expect.objectContaining({
			method: 'DELETE',
			headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
		}))
	})

	it('pushTemplate posts tags and template name', async () => {
		mockFetchResponse({ results: [] })

		await pushTemplate(['work'], 'dev-template')

		expect(fetch).toHaveBeenCalledWith('/api/v1/fanout/push-template', expect.objectContaining({
			method: 'POST',
			body: JSON.stringify({ tags: ['work'], template: 'dev-template' }),
			headers: expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }),
		}))
	})

	it('surfaces the server error message on failure', async () => {
		mockFetchResponse({ error: 'invalid tag name' }, 400)

		await expect(setTags('laptop', ['BAD NAME'])).rejects.toThrow('invalid tag name')
	})
})
