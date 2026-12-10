import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { MachineDetail } from './MachineDetail'
import { jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

// The Hosts tab's view of the machine's managed hosts block, from
// GET /api/v1/machines/{name} as the hub writes it: `groups` and `truncated`
// are left out (omitempty) by a machine without the hosts grant, by an older
// envmgr and when nothing was cut; a Go nil list arrives as null.

function machineWithHosts(hosts: unknown) {
	return {
		name: 'devbox',
		role: 'rw',
		caps: ['inventory', 'hosts'],
		enrolledAt: '2026-12-01T10:00:00Z',
		online: true,
		inventory: {
			system: { os: 'linux', arch: 'amd64', hostname: 'devbox', envmgrVersion: '1.0.0-beta.5', shells: null },
			profiles: null,
			...(hosts === undefined ? {} : { hosts }),
			hash: '1a2b3c',
			collectedAt: '2026-12-09T08:00:00Z',
		},
	}
}

const reportedGroups = [
	{ name: 'default', enabled: true, entries: [
		{ ip: '10.0.0.1', hostnames: ['api.local', 'www.api.local'] },
		{ ip: 'fd00::7', hostnames: ['db.local'] },
	] },
	{ name: 'lab', enabled: false, entries: [{ ip: '10.9.9.9', hostnames: ['lab.local'] }] },
	{ name: 'profile:dev', enabled: true, entries: null },
]

async function openHosts(hosts: unknown) {
	routeFetch({ 'GET /api/v1/machines/devbox': () => jsonResponse(machineWithHosts(hosts)) })
	render(
		<MemoryRouter initialEntries={['/machines/devbox']}>
			<Routes>
				<Route path="/machines/:name" element={<MachineDetail />} />
			</Routes>
		</MemoryRouter>,
	)
	await screen.findByRole('heading', { name: 'devbox' })
	fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
}

const rowsOf = (table: HTMLElement) =>
	within(table).getAllByRole('row').slice(1).map((row) =>
		within(row).getAllByRole('cell').map((cell) => cell.textContent))

describe('MachineDetail Hosts tab: the managed block', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('shows a table per reported group with its state and entries, and the applied profile', async () => {
		await openHosts({ hasManagedBlock: true, groupCount: 3, appliedProfile: 'dev', groups: reportedGroups })

		expect(screen.getByText('Applied: dev')).toBeInTheDocument()
		const def = screen.getByRole('table', { name: 'Hosts group default' })
		expect(rowsOf(def)).toEqual([
			['10.0.0.1', 'api.local www.api.local'],
			['fd00::7', 'db.local'],
		])
		expect(within(def).getByRole('columnheader', { name: 'IP address' })).toBeInTheDocument()
		expect(within(def).getByRole('columnheader', { name: 'Hostnames' })).toBeInTheDocument()

		// Each group's name sits with its own Enabled/Disabled chip.
		const defHeading = screen.getByRole('heading', { name: 'default' })
		expect(within(defHeading.parentElement!).getByText('Enabled')).toBeInTheDocument()
		const labHeading = screen.getByRole('heading', { name: 'lab' })
		expect(within(labHeading.parentElement!).getByText('Disabled')).toBeInTheDocument()
		expect(within(labHeading.parentElement!).queryByText('Enabled')).not.toBeInTheDocument()
		expect(rowsOf(screen.getByRole('table', { name: 'Hosts group lab' }))).toEqual([['10.9.9.9', 'lab.local']])

		// A group without entries (null from the hub) says so.
		expect(screen.getByRole('heading', { name: 'profile:dev' })).toBeInTheDocument()
		expect(screen.getByText('No entries in this group')).toBeInTheDocument()

		expect(screen.queryByText(/does not report the entries/)).not.toBeInTheDocument()
		expect(screen.queryByText(/cut short/)).not.toBeInTheDocument()
		expect(screen.queryByText('Managed Hosts Block')).not.toBeInTheDocument()
		// The write forms stay below the block.
		expect(screen.getByRole('button', { name: 'Add entry' })).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('adds a fixed note when the machine cut the list', async () => {
		await openHosts({ hasManagedBlock: true, groupCount: 70, truncated: true, groups: reportedGroups.slice(0, 1) })

		expect(screen.getByRole('alert')).toHaveTextContent(
			'The list is cut short: the machine sends at most 64 groups, 256 entries per group, 1024 entries in all and 16 hostnames per entry.')
		expect(screen.getByRole('table', { name: 'Hosts group default' })).toBeInTheDocument()
	})

	it('says the machine does not report the entries when the block exists without groups', async () => {
		await openHosts({ hasManagedBlock: true, groupCount: 3, appliedProfile: 'dev' })

		expect(screen.getByText('3 groups; this machine does not report the entries')).toBeInTheDocument()
		expect(screen.getByText('Applied: dev')).toBeInTheDocument()
		expect(screen.queryByRole('table')).not.toBeInTheDocument()
	})

	it('reads a null group list as not reported', async () => {
		await openHosts({ hasManagedBlock: true, groupCount: 1, groups: null })

		expect(screen.getByText('1 group; this machine does not report the entries')).toBeInTheDocument()
	})

	it('keeps the empty state when there is no managed block', async () => {
		await openHosts({ hasManagedBlock: false, groupCount: 0 })

		expect(screen.getByText('(empty)')).toBeInTheDocument()
		expect(screen.queryByText(/does not report/)).not.toBeInTheDocument()
		expect(screen.queryByRole('table')).not.toBeInTheDocument()
	})

	it('keeps Not configured when the inventory has no hosts part', async () => {
		await openHosts(undefined)

		expect(screen.getByText('Not configured')).toBeInTheDocument()
	})

	it('renders names and addresses as text, never as markup', async () => {
		await openHosts({ hasManagedBlock: true, groupCount: 1, groups: [
			{ name: '<img src=x onerror=alert(1)>', enabled: true, entries: [
				{ ip: '<b>10.0.0.1</b>', hostnames: ['<script>alert(1)</script>'] },
			] },
		] })

		expect(screen.getByRole('heading', { name: '<img src=x onerror=alert(1)>' })).toBeInTheDocument()
		expect(screen.getByText('<b>10.0.0.1</b>')).toBeInTheDocument()
		expect(screen.getByText('<script>alert(1)</script>')).toBeInTheDocument()
		expect(document.querySelector('img')).toBeNull()
		expect(document.querySelector('script')).toBeNull()
		expect(document.querySelector('td b')).toBeNull()
	})
})
