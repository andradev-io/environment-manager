import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { Machines } from './Machines'
import { callsTo, jsonResponse, pending, routeFetch } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

// GET /api/v1/machines exactly as the hub writes it: `caps` is always an
// array, `[]` for a machine holding no grant; `system` is left out until the
// machine uploads an inventory and `lastSeen` for a machine never seen
// (omitempty). laptop holds no grant at all, which the panel's own grant
// removal produces.
const machinesBody = {
	machines: [
		{ name: 'laptop', role: 'rw', caps: [], enrolledAt: '2026-12-01T10:00:00Z', lastSeen: '2026-12-08T09:00:00Z', online: true },
		{
			name: 'desktop',
			role: 'ro',
			caps: ['inventory', 'hosts'],
			enrolledAt: '2026-12-02T10:00:00Z',
			online: false,
			system: { os: 'linux', arch: 'amd64', distroId: 'debian', distroVersion: '12', hostname: 'desktop', envmgrVersion: '1.0.0-beta.5', shells: null },
		},
	],
}

const noInvites = { invites: [], address: 'hub.example:7777', loopback: false }

function renderMachines() {
	return render(
		<MemoryRouter initialEntries={['/machines']}>
			<Machines />
		</MemoryRouter>,
	)
}

describe('Machines', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('renders a machine without caps next to one with caps', async () => {
		routeFetch({
			'GET /api/v1/invites': () => jsonResponse(noInvites),
			'GET /api/v1/machines': () => jsonResponse(machinesBody),
			'GET /api/v1/tags': () => jsonResponse({ tags: { desktop: ['work'] } }),
		})

		renderMachines()

		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(screen.getByText('desktop')).toBeInTheDocument()
		expect(screen.getByText('1 online')).toBeInTheDocument()
		expect(screen.getByText('Last seen: never')).toBeInTheDocument()
		expect(screen.getByText('linux/amd64')).toBeInTheDocument()
		expect(screen.getByText('inventory')).toBeInTheDocument()
		expect(screen.getByText('hosts')).toBeInTheDocument()
		expect(await screen.findByText('work')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('copes with an older hub that leaves caps out for a machine without grants', async () => {
		const laptopFromOlderHub: Record<string, unknown> = { ...machinesBody.machines[0] }
		delete laptopFromOlderHub.caps
		routeFetch({
			'GET /api/v1/invites': () => jsonResponse(noInvites),
			'GET /api/v1/machines': () => jsonResponse({ machines: [laptopFromOlderHub, machinesBody.machines[1]] }),
			'GET /api/v1/tags': () => jsonResponse({ tags: {} }),
		})

		renderMachines()

		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(screen.getByText('desktop')).toBeInTheDocument()
		// Only desktop's grants show; laptop shows none and nothing broken.
		expect(screen.getAllByText('inventory')).toHaveLength(1)
		expect(screen.getAllByText('hosts')).toHaveLength(1)
		expect(screen.queryByText(/undefined/)).not.toBeInTheDocument()
	})

	it('keeps tag editing off until the tag list has loaded', async () => {
		routeFetch({
			'GET /api/v1/invites': () => jsonResponse(noInvites),
			'GET /api/v1/machines': () => jsonResponse(machinesBody),
			'GET /api/v1/tags': () => pending(),
		})

		renderMachines()
		await screen.findByText('laptop')

		const tagButtons = screen.getAllByRole('button', { name: /^Tags for / })
		expect(tagButtons).toHaveLength(2)
		tagButtons.forEach((button) => expect(button).toBeDisabled())
	})

	it('shows a failed tag list with Retry, and editing comes back once it loads', async () => {
		let tagCalls = 0
		routeFetch({
			'GET /api/v1/invites': () => jsonResponse(noInvites),
			'GET /api/v1/machines': () => jsonResponse(machinesBody),
			'GET /api/v1/tags': () => {
				tagCalls += 1
				// The hub answers a failed tags read as 500 "internal error".
				return tagCalls === 1
					? jsonResponse({ error: 'internal error' }, 500)
					: jsonResponse({ tags: { laptop: ['work', 'prod'] } })
			},
		})

		renderMachines()

		expect(await screen.findByText(/Tags could not be loaded \(internal error\)/)).toBeInTheDocument()
		screen.getAllByRole('button', { name: /^Tags for / }).forEach((button) => expect(button).toBeDisabled())

		fireEvent.click(screen.getByRole('button', { name: /retry/i }))

		await waitFor(() => {
			screen.getAllByRole('button', { name: /^Tags for / }).forEach((button) => expect(button).toBeEnabled())
		})
		expect(screen.queryByText(/Tags could not be loaded/)).not.toBeInTheDocument()
		expect(tagCalls).toBe(2)
	})

	it('names each Tags button after its machine, keeping the visible text', async () => {
		routeFetch({
			'GET /api/v1/invites': () => jsonResponse(noInvites),
			'GET /api/v1/machines': () => jsonResponse(machinesBody),
			'GET /api/v1/tags': () => jsonResponse({ tags: { desktop: ['work'] } }),
		})

		renderMachines()
		await screen.findByText('work')

		for (const machine of ['laptop', 'desktop']) {
			expect(screen.getByRole('button', { name: `Tags for ${machine}` })).toHaveTextContent(/^Tags$/)
		}
		await waitFor(() => {
			expect(screen.getByRole('button', { name: 'Tags for desktop' })).toBeEnabled()
		})

		// The button opens its own machine's editor, seeded with its tags.
		fireEvent.click(screen.getByRole('button', { name: 'Tags for desktop' }))
		const dialog = screen.getByRole('dialog', { name: 'Tags for desktop' })
		expect(within(dialog).getByText('work')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('seeds the tags editor from the loaded list, so a save keeps the existing tags', async () => {
		routeFetch({
			'GET /api/v1/invites': () => jsonResponse(noInvites),
			'GET /api/v1/machines': () => jsonResponse(machinesBody),
			'GET /api/v1/tags': () => jsonResponse({ tags: { laptop: ['work', 'prod'] } }),
			'POST /api/v1/tags': () => jsonResponse({ ok: true }),
		})

		renderMachines()
		await screen.findByText('prod')
		await waitFor(() => {
			expect(screen.getByRole('button', { name: 'Tags for laptop' })).toBeEnabled()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Tags for laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('New tag'), { target: { value: 'linux' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Add' }))
		fireEvent.click(within(dialog).getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(callsTo('POST /api/v1/tags')).toEqual([{ machine: 'laptop', tags: ['work', 'prod', 'linux'] }])
		})
	})
})
