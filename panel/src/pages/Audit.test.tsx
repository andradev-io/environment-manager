import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { Audit } from './Audit'
import * as api from '../api/phasec'
import type { AuditEntry } from '../api/phasec'
import { ApiError } from '../api/http'
import { useAudit } from '../hooks/usePhaseC'
import { HUB_AUDIT_OPS } from '../test-utils/hubAuditOps'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

vi.mock('../api/phasec', () => ({
	exportAuditJsonl: vi.fn(),
}))

vi.mock('../hooks/usePhaseC', () => ({
	useAudit: vi.fn(),
}))

// Entries as the hub writes them: a relay to an offline machine is audited
// with the short error "offline".
const entries: AuditEntry[] = [
	{
		ts: '2026-12-07T10:00:00Z',
		who: 'admin',
		machine: 'laptop',
		op: 'profiles.set',
		profile: 'dev',
		variable: 'API_URL',
		result: 'ok',
	},
	{
		ts: '2026-12-07T09:00:00Z',
		who: 'admin',
		machine: 'desktop',
		op: 'profiles.delete',
		profile: 'old',
		result: 'error',
		error: 'offline',
	},
]

// An entry of the next older page: a profile's hosts applied from the panel,
// which the hub audits as "hosts.apply-profile".
const olderEntries: AuditEntry[] = [
	{
		ts: '2026-12-06T08:00:00Z',
		who: 'admin',
		machine: 'laptop',
		op: 'hosts.apply-profile',
		profile: 'dev',
		result: 'ok',
	},
]

// Entries whose object is only in target, group or tags, as the hub writes
// them: `profile` is always sent (empty when the op has none), `target`,
// `group` and `tags` only when set.
const objectEntries: AuditEntry[] = [
	{ ts: '2026-12-07T12:00:00Z', who: 'admin', machine: 'laptop', op: 'grants.remove', profile: '', target: 'hosts', result: 'ok' },
	{ ts: '2026-12-07T11:00:00Z', who: 'admin', machine: '', op: 'tokens.revoke', profile: '', target: 'ci', result: 'ok' },
	{ ts: '2026-12-07T10:30:00Z', who: 'token:ci', machine: 'laptop', op: 'hosts.add', profile: '', group: 'lab', target: 'api.local,www.local', result: 'ok' },
	{ ts: '2026-12-07T10:20:00Z', who: 'admin', machine: 'laptop', op: 'hosts.group.disable', profile: '', group: 'lab', result: 'error', error: 'offline' },
	{ ts: '2026-12-07T10:10:00Z', who: 'admin', machine: 'laptop', op: 'fanout.set', profile: 'dev', variable: 'API_URL', tags: ['work', 'gpu'], result: 'ok' },
	{ ts: '2026-12-07T10:05:00Z', who: 'admin', machine: 'laptop', op: 'tags.set', profile: '', tags: ['work'], result: 'ok' },
]

describe('Audit', () => {
	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	function mockUseAudit(overrides: Partial<ReturnType<typeof useAudit>> = {}) {
		vi.mocked(useAudit).mockReturnValue({
			entries,
			loading: false,
			fetching: false,
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	// lastQuery is the (limit, before) the page asked useAudit for last.
	function lastQuery(): unknown[] {
		const calls = vi.mocked(useAudit).mock.calls
		return calls[calls.length - 1]
	}

	function stubDownload() {
		const blobs: Blob[] = []
		const createObjectURL = vi.fn((blob: Blob) => {
			blobs.push(blob)
			return 'blob:test'
		})
		const revokeObjectURL = vi.fn()
		Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
		Object.defineProperty(URL, 'revokeObjectURL', { value: revokeObjectURL, configurable: true })
		const fileNames: string[] = []
		const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
			fileNames.push(this.download)
		})
		return { blobs, fileNames, createObjectURL, revokeObjectURL, clickSpy }
	}

	it('uses only ops the hub writes in its fixtures', () => {
		for (const entry of [...entries, ...olderEntries, ...objectEntries]) {
			expect(HUB_AUDIT_OPS).toContain(entry.op)
		}
	})

	// detailsOf is the Details cell of the row of one op.
	function detailsOf(op: string): HTMLElement {
		const row = screen.getByRole('row', { name: new RegExp(op.replaceAll('.', '\\.')) })
		const cells = within(row).getAllByRole('cell')
		const header = screen.getAllByRole('columnheader').map((cell) => cell.textContent)
		return cells[header.indexOf('Details')]
	}

	it('shows the grant a grants.remove removed and the token a tokens.revoke revoked', () => {
		mockUseAudit({ entries: objectEntries })
		render(<Audit />)

		expect(detailsOf('grants.remove')).toHaveTextContent(/^Target: hosts$/)
		expect(detailsOf('tokens.revoke')).toHaveTextContent(/^Target: ci$/)
	})

	it('shows the hosts group, the hostnames and the tags an entry carries', () => {
		mockUseAudit({ entries: objectEntries })
		render(<Audit />)

		expect(detailsOf('hosts.add')).toHaveTextContent(/^Target: api\.local,www\.localGroup: lab$/)
		expect(detailsOf('hosts.group.disable')).toHaveTextContent(/^Group: lab$/)
		expect(detailsOf('fanout.set')).toHaveTextContent(/^Tags: work, gpu$/)
		expect(detailsOf('tags.set')).toHaveTextContent(/^Tags: work$/)
	})

	// Phase G: a config-server source attach carries app and env beside the
	// server in target; a detach carries none of them.
	const configEntries: AuditEntry[] = [
		{ ts: '2026-12-10T10:00:00Z', who: 'vini', machine: 'laptop', op: 'profiles.source-attach', profile: 'dev', target: 'https://config.example.com/tenant-a', app: 'billing', env: 'dev', result: 'ok' },
		{ ts: '2026-12-10T09:00:00Z', who: 'token:ci', machine: 'laptop', op: 'profiles.source-detach', profile: 'dev', result: 'ok' },
	]

	it('shows app/env on <server> for a source attach, and nothing for a detach', () => {
		mockUseAudit({ entries: configEntries })
		render(<Audit />)

		expect(screen.getByText('profiles.source-attach')).toBeInTheDocument()
		expect(screen.getByText('profiles.source-detach')).toBeInTheDocument()
		expect(detailsOf('profiles.source-attach')).toHaveTextContent(/^Source: billing\/dev on https:\/\/config\.example\.com\/tenant-a$/)
		expect(detailsOf('profiles.source-detach')).toHaveTextContent(/^$/)
	})

	it('keeps the target line for an attach entry without app and env, and for other ops', () => {
		mockUseAudit({ entries: [{ ...configEntries[0], app: undefined, env: undefined }, { ...objectEntries[0], app: 'x', env: 'y' }] })
		render(<Audit />)

		expect(detailsOf('profiles.source-attach')).toHaveTextContent(/^Target: https:\/\/config\.example\.com\/tenant-a$/)
		expect(detailsOf('grants.remove')).toHaveTextContent(/^Target: hosts$/)
	})

	it('shows the name and the URL of a saved config server', () => {
		const entry: AuditEntry = { ts: '2026-12-24T10:00:00Z', who: 'vini', machine: '', op: 'config-servers.create', target: 'home', server: 'https://home.example', result: 'ok' }
		expect(HUB_AUDIT_OPS).toContain(entry.op)
		mockUseAudit({ entries: [entry] })
		render(<Audit />)

		expect(detailsOf('config-servers.create')).toHaveTextContent(/^Target: homeServer: https:\/\/home\.example$/)
	})

	it('shows what an invite gives', () => {
		const entry: AuditEntry = { ts: '2026-12-27T10:00:00Z', who: 'vini', machine: '', op: 'invites.create', target: 'laptop', role: 'ro', grants: ['hosts', 'inventory'], result: 'ok' }
		expect(HUB_AUDIT_OPS).toContain(entry.op)
		mockUseAudit({ entries: [entry] })
		render(<Audit />)

		expect(detailsOf('invites.create')).toHaveTextContent(/^Target: laptopAccess: roGrants: hosts, inventory$/)
	})

	it('leaves the Details cell empty for an entry with no target, group or tags', () => {
		mockUseAudit()
		render(<Audit />)

		expect(detailsOf('profiles.set')).toHaveTextContent(/^$/)
		expectUniqueControlNames()
	})

	it('renders audit entries with result and error text', () => {
		mockUseAudit()
		render(<Audit />)

		expect(screen.getByText('AUDIT LOG')).toBeInTheDocument()
		expect(screen.getByText('profiles.set')).toBeInTheDocument()
		expect(screen.getByText('profiles.delete')).toBeInTheDocument()
		expect(screen.getByText('API_URL')).toBeInTheDocument()
		expect(screen.getByText('offline')).toBeInTheDocument()
		expect(screen.getByText('ok')).toBeInTheDocument()
		expect(screen.getByText('error')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('shows the empty state when there are no entries', () => {
		mockUseAudit({ entries: [] })
		render(<Audit />)

		expect(screen.getByText(/No audit entries yet/)).toBeInTheDocument()
	})

	it('shows the error state with retry', () => {
		// The hub answers a failed audit read as 500 "internal error".
		mockUseAudit({ error: 'internal error', entries: [] })
		render(<Audit />)

		expect(screen.getByText('internal error')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: /retry/i })).toBeInTheDocument()
	})

	it('starts on the newest page and pages back with the next cursor', () => {
		mockUseAudit({ next: 'cursor-1' })
		render(<Audit />)

		expect(lastQuery()).toEqual([200, undefined])
		expect(screen.getByText('Page 1')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: /^newer$/i })).toBeDisabled()
		expect(screen.getByRole('button', { name: /^newest$/i })).toBeDisabled()

		mockUseAudit({ next: 'cursor-2' })
		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))
		expect(lastQuery()).toEqual([200, 'cursor-1'])
		expect(screen.getByText('Page 2')).toBeInTheDocument()

		mockUseAudit({ next: undefined })
		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))
		expect(lastQuery()).toEqual([200, 'cursor-2'])
		expect(screen.getByText('Page 3')).toBeInTheDocument()
		// The last page: nothing older.
		expect(screen.getByRole('button', { name: /^older$/i })).toBeDisabled()

		fireEvent.click(screen.getByRole('button', { name: /^newer$/i }))
		expect(lastQuery()).toEqual([200, 'cursor-1'])

		fireEvent.click(screen.getByRole('button', { name: /^newest$/i }))
		expect(lastQuery()).toEqual([200, undefined])
		expect(screen.getByText('Page 1')).toBeInTheDocument()
	})

	it('goes back to the newest page when the page size changes', () => {
		mockUseAudit({ next: 'cursor-1' })
		render(<Audit />)
		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))
		expect(lastQuery()).toEqual([200, 'cursor-1'])

		fireEvent.mouseDown(screen.getByRole('combobox', { name: /per page/i }))
		fireEvent.click(screen.getByRole('option', { name: '50' }))

		expect(lastQuery()).toEqual([50, undefined])
	})

	it('turns paging off while a page loads', () => {
		mockUseAudit({ next: 'cursor-1', fetching: true })
		render(<Audit />)

		expect(screen.getByRole('button', { name: /^older$/i })).toBeDisabled()
	})

	it('keeps the shown page label and marks the rows busy until the requested page arrives', () => {
		mockUseAudit({ next: 'cursor-1' })
		const { rerender } = render(<Audit />)
		expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
		expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'false')

		// Older: while page 2 loads, the hook still holds page 1's rows.
		mockUseAudit({ next: 'cursor-1', fetching: true })
		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))

		expect(lastQuery()).toEqual([200, 'cursor-1'])
		expect(screen.getByText('profiles.set')).toBeInTheDocument()
		expect(screen.getByText('Page 1')).toBeInTheDocument()
		expect(screen.queryByText('Page 2')).not.toBeInTheDocument()
		expect(screen.getByRole('progressbar', { name: 'Loading entries...' })).toBeInTheDocument()
		expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'true')

		// Page 2's rows arrive: now the label names them.
		mockUseAudit({ entries: olderEntries })
		rerender(<Audit />)

		expect(screen.getByText('hosts.apply-profile')).toBeInTheDocument()
		expect(screen.queryByText('profiles.set')).not.toBeInTheDocument()
		expect(screen.getByText('Page 2')).toBeInTheDocument()
		expect(screen.queryByText('Page 1')).not.toBeInTheDocument()
		expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
		expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'false')
	})

	it('keeps the shown page label while going back to a newer page', () => {
		mockUseAudit({ next: 'cursor-1' })
		const { rerender } = render(<Audit />)
		mockUseAudit({ entries: olderEntries })
		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))
		expect(screen.getByText('Page 2')).toBeInTheDocument()

		// Newer: page 2's rows stay under its own label until page 1 arrives.
		mockUseAudit({ entries: olderEntries, fetching: true })
		fireEvent.click(screen.getByRole('button', { name: /^newer$/i }))

		expect(lastQuery()).toEqual([200, undefined])
		expect(screen.getByText('hosts.apply-profile')).toBeInTheDocument()
		expect(screen.getByText('Page 2')).toBeInTheDocument()
		expect(screen.getByRole('progressbar')).toBeInTheDocument()

		mockUseAudit({ next: 'cursor-1' })
		rerender(<Audit />)

		expect(screen.getByText('profiles.set')).toBeInTheDocument()
		expect(screen.getByText('Page 1')).toBeInTheDocument()
		expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
	})

	it('keeps an empty older page\'s message until the newest page arrives', () => {
		mockUseAudit({ next: 'cursor-1' })
		const { rerender } = render(<Audit />)
		mockUseAudit({ entries: [] })
		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))
		expect(screen.getByText('No older entries.')).toBeInTheDocument()

		// Back to the newest page: the empty older page keeps its own message
		// until the newest page's rows arrive.
		mockUseAudit({ entries: [], fetching: true })
		fireEvent.click(screen.getByRole('button', { name: /^newest$/i }))
		expect(screen.getByText('No older entries.')).toBeInTheDocument()
		expect(screen.getByText('Page 2')).toBeInTheDocument()

		mockUseAudit({ next: 'cursor-1' })
		rerender(<Audit />)
		expect(screen.getByText('Page 1')).toBeInTheDocument()
		expect(screen.getByText('profiles.set')).toBeInTheDocument()
	})

	it('exports the whole log as JSON Lines', async () => {
		mockUseAudit()
		const jsonl = `${JSON.stringify(entries[1])}\n${JSON.stringify(entries[0])}\n`
		vi.mocked(api.exportAuditJsonl).mockResolvedValueOnce(jsonl)
		const download = stubDownload()

		render(<Audit />)
		fireEvent.click(screen.getByRole('button', { name: /export/i }))

		await waitFor(() => {
			expect(vi.mocked(api.exportAuditJsonl)).toHaveBeenCalledTimes(1)
		})
		await waitFor(() => {
			expect(download.clickSpy).toHaveBeenCalledTimes(1)
		})
		expect(download.createObjectURL).toHaveBeenCalledTimes(1)
		expect(download.revokeObjectURL).toHaveBeenCalledTimes(1)
		expect(download.fileNames).toEqual(['envmgr-audit.jsonl'])
		expect(download.blobs[0].type).toBe('application/x-ndjson')
		expect(await download.blobs[0].text()).toBe(jsonl)
	})

	it('shows an error when the export request fails', async () => {
		mockUseAudit()
		// A page read failed on the hub (500 "internal error").
		vi.mocked(api.exportAuditJsonl).mockRejectedValueOnce(new ApiError(500, 'internal error'))

		render(<Audit />)
		fireEvent.click(screen.getByRole('button', { name: /export/i }))

		await waitFor(() => {
			expect(screen.getByText(/Export failed/)).toBeInTheDocument()
		})
		expect(screen.getByText('Export failed: internal error')).toBeInTheDocument()
	})
})
