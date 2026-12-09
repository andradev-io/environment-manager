import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  fetchAudit,
  fetchAllAuditEntries,
  exportAuditJsonl,
  fetchTags,
  setTags,
  fanoutUse,
  putTemplate,
  deleteTemplate,
  pushTemplate,
} from './phasec'
import type { AuditEntry } from './phasec'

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

	function entry(n: number): AuditEntry {
		return {
			ts: `2026-12-07T10:00:0${n}Z`,
			who: 'admin',
			machine: 'laptop',
			op: 'profiles.set',
			profile: 'dev',
			variable: `VAR_${n}`,
			result: 'ok',
		}
	}

	it('fetchAudit passes the limit in the query string without a CSRF header', async () => {
		// The backend wraps the list: {"entries": [...]}.
		mockFetchResponse({ entries: [{ ts: '2026-12-07T10:00:00Z', who: 'admin', machine: 'laptop', op: 'profiles.set', result: 'ok' }] })

		const result = await fetchAudit({ limit: 200 })

		expect(result.entries).toHaveLength(1)
		expect(result.next).toBeUndefined()
		expect(fetch).toHaveBeenCalledWith('/api/v1/audit?limit=200', expect.objectContaining({ method: 'GET' }))
		const callArgs = vi.mocked(fetch).mock.calls[0][1] as RequestInit
		expect(callArgs.headers).not.toHaveProperty('X-CSRF-Token')
	})

	it('fetchAudit sends the before cursor and returns the next one', async () => {
		mockFetchResponse({ entries: [entry(2), entry(1)], next: 'cursor-older+/=' })

		const page = await fetchAudit({ limit: 50, before: 'cursor-a' })

		expect(fetch).toHaveBeenCalledWith('/api/v1/audit?limit=50&before=cursor-a', expect.anything())
		expect(page.entries.map((e) => e.variable)).toEqual(['VAR_2', 'VAR_1'])
		expect(page.next).toBe('cursor-older+/=')
	})

	it('fetchAudit reads a null entry list as empty', async () => {
		mockFetchResponse({ entries: null })

		const page = await fetchAudit({ limit: 50 })

		expect(page.entries).toEqual([])
	})

	it('exportAuditJsonl pages through every entry and returns JSON Lines, oldest first', async () => {
		// Newest first, page by page, as the hub serves them; the last page has no `next`.
		mockFetchResponse({ entries: [entry(5), entry(4)], next: 'c1' })
		mockFetchResponse({ entries: [entry(3), entry(2)], next: 'c2' })
		mockFetchResponse({ entries: [entry(1)] })

		const jsonl = await exportAuditJsonl()

		const urls = vi.mocked(fetch).mock.calls.map((call) => call[0])
		expect(urls).toEqual([
			'/api/v1/audit?limit=1000',
			'/api/v1/audit?limit=1000&before=c1',
			'/api/v1/audit?limit=1000&before=c2',
		])
		expect(jsonl.endsWith('\n')).toBe(true)
		const lines = jsonl.trimEnd().split('\n')
		expect(lines).toHaveLength(5)
		expect(lines.map((line) => (JSON.parse(line) as AuditEntry).variable)).toEqual(['VAR_1', 'VAR_2', 'VAR_3', 'VAR_4', 'VAR_5'])
		expect(JSON.parse(lines[0])).toEqual(entry(1))
	})

	it('fetchAllAuditEntries stops instead of looping when the hub repeats a cursor', async () => {
		mockFetchResponse({ entries: [entry(3)], next: 'same' })
		mockFetchResponse({ entries: [entry(2)], next: 'same' })

		await expect(fetchAllAuditEntries()).rejects.toThrow(/did not advance/)
		expect(fetch).toHaveBeenCalledTimes(2)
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

	it('putTemplate sends null for a variable that keeps its stored value', async () => {
		mockFetchResponse({ ok: true })

		await putTemplate('dev', { API_URL: null, DB_PASSWORD: 'rotated' })

		const init = vi.mocked(fetch).mock.calls[0][1] as RequestInit
		expect(JSON.parse(init.body as string)).toEqual({ vars: { API_URL: null, DB_PASSWORD: 'rotated' } })
	})

	it('putTemplate creates with ?create=1 and surfaces the 409 for an existing name', async () => {
		mockFetchResponse({ error: 'template already exists' }, 409)

		await expect(putTemplate('dev', { API_URL: 'x' }, { create: true })).rejects.toThrow('template already exists')
		expect(fetch).toHaveBeenCalledWith('/api/v1/templates/dev?create=1', expect.objectContaining({ method: 'PUT' }))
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
		const refused = "invalid tag name (use letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 characters)"
		mockFetchResponse({ error: refused }, 400)

		await expect(setTags('laptop', ['BAD NAME'])).rejects.toThrow(refused)
	})
})
