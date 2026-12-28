import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { Machines } from './Machines'
import { callsTo, deferred, inTurn, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

const target = { address: 'hub.example:7777', loopback: false }
const laptop = { name: 'laptop', role: 'rw', caps: ['inventory'], createdAt: '2026-12-27T10:00:00Z', expiresAt: '2026-12-27T10:15:00Z' }
const enrolled = { name: 'laptop', role: 'rw', caps: ['inventory'], enrolledAt: '2026-12-27T10:05:00Z', online: true }
const CODE = 'eyJhIjoiaHViIn0'

function renderPage(routes: Record<string, RouteHandler> = {}) {
	routeFetch({
		'GET /api/v1/machines': () => jsonResponse({ machines: [] }),
		'GET /api/v1/tags': () => jsonResponse({ tags: {} }),
		'GET /api/v1/invites': () => jsonResponse({ invites: [], ...target }),
		...routes,
	})
	return render(
		<MemoryRouter>
			<Machines />
		</MemoryRouter>,
	)
}

async function openDialog() {
	fireEvent.click(await screen.findByRole('button', { name: 'Invite machine' }))
	return within(await screen.findByRole('dialog'))
}

function fill(dialog: ReturnType<typeof within>, name: string, code = '123456') {
	fireEvent.change(dialog.getByRole('textbox', { name: 'Machine name' }), { target: { value: name } })
	fireEvent.change(dialog.getByRole('textbox', { name: 'TOTP Code' }), { target: { value: code } })
}

const create = (dialog: ReturnType<typeof within>) => dialog.getByRole('button', { name: 'Create invite' })

describe('Machines: invites', () => {
	const writeText = vi.fn(async () => {})

	beforeEach(() => {
		writeText.mockClear()
		vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
	})

	afterEach(() => {
		vi.unstubAllGlobals()
		vi.restoreAllMocks()
	})

	it('offers the invite on an empty page and shows the join command once', async () => {
		renderPage({
			'GET /api/v1/invites': inTurn(
				() => jsonResponse({ invites: [], ...target }),
				() => jsonResponse({ invites: [laptop], ...target }),
			),
			'POST /api/v1/invites': () => jsonResponse({ code: CODE, invite: laptop }, 201),
		})
		expect(await screen.findByText('No machines yet. Invite one to get started.')).toBeInTheDocument()

		const dialog = await openDialog()
		expect(await dialog.findByText('The machine will connect to hub.example:7777.')).toBeInTheDocument()
		expect(create(dialog)).toBeDisabled()
		expectUniqueControlNames()
		fill(dialog, ' laptop ')
		fireEvent.click(create(dialog))

		expect(await screen.findByText(`envmgr join ${CODE}`)).toBeInTheDocument()
		expect(callsTo('POST /api/v1/invites')).toEqual([
			{ name: 'laptop', role: 'rw', caps: ['inventory'], expires: '15m', totp: '123456' },
		])
		fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
		await waitFor(() => expect(writeText).toHaveBeenCalledWith(`envmgr join ${CODE}`))

		// Escape does not lose the only copy of the code.
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(screen.getByText(`envmgr join ${CODE}`)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Done' }))
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
		expect(screen.queryByText(new RegExp(CODE))).not.toBeInTheDocument()
		expect(await screen.findByRole('button', { name: 'Cancel the invite for laptop' })).toBeInTheDocument()
	})

	it('sends read only, the grants and the time chosen', async () => {
		renderPage({ 'POST /api/v1/invites': () => jsonResponse({ code: CODE, invite: laptop }, 201) })
		const dialog = await openDialog()
		fill(dialog, 'kiosk')
		fireEvent.mouseDown(dialog.getByRole('combobox', { name: 'Access' }))
		fireEvent.click(await screen.findByRole('option', { name: 'Read only' }))
		fireEvent.mouseDown(dialog.getByRole('combobox', { name: 'The code works for' }))
		fireEvent.click(await screen.findByRole('option', { name: '24 hours' }))
		fireEvent.click(dialog.getByRole('checkbox', { name: 'Collect its inventory' }))
		fireEvent.click(dialog.getByRole('checkbox', { name: 'Allow hosts changes' }))
		fireEvent.click(create(dialog))

		await screen.findByText(`envmgr join ${CODE}`)
		expect(callsTo('POST /api/v1/invites')).toEqual([
			{ name: 'kiosk', role: 'ro', caps: ['hosts'], expires: '24h', totp: '123456' },
		])
	})

	it('keeps the form after a refusal but asks for a new code', async () => {
		renderPage({
			'POST /api/v1/invites': inTurn(
				() => jsonResponse({ error: 'invalid TOTP code' }, 401),
				() => jsonResponse({ error: 'a machine with this name is already enrolled; revoke it first or use another name' }, 409),
			),
		})
		const dialog = await openDialog()
		fill(dialog, 'laptop')
		fireEvent.click(create(dialog))
		await dialog.findByRole('alert')
		expect(dialog.getByRole('textbox', { name: 'Machine name' })).toHaveValue('laptop')
		expect(dialog.getByRole('textbox', { name: 'TOTP Code' })).toHaveValue('')
		expect(create(dialog)).toBeDisabled()

		fill(dialog, 'laptop', '654321')
		fireEvent.click(create(dialog))
		expect(await dialog.findByText(/already enrolled/)).toBeInTheDocument()
	})

	it('sends one request however often create is pressed, and stays open meanwhile', async () => {
		const answer = deferred()
		renderPage({ 'POST /api/v1/invites': answer.handler })
		const dialog = await openDialog()
		fill(dialog, 'laptop')
		fireEvent.click(create(dialog))
		fireEvent.submit(dialog.getByRole('textbox', { name: 'Machine name' }))
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(screen.getByRole('dialog')).toBeInTheDocument()
		expect(callsTo('POST /api/v1/invites')).toHaveLength(1)
		answer.answer(jsonResponse({ code: CODE, invite: laptop }, 201))
		expect(await screen.findByText(`envmgr join ${CODE}`)).toBeInTheDocument()
	})

	it('refuses a bad name before sending', async () => {
		renderPage()
		const dialog = await openDialog()
		fill(dialog, 'my laptop')
		expect(create(dialog)).toBeDisabled()
		expect(dialog.getByRole('textbox', { name: 'Machine name' })).toBeInvalid()
	})

	it('says what to do when the hub has no address machines can dial', async () => {
		renderPage({
			'GET /api/v1/invites': () => jsonResponse({ invites: [], address: '', loopback: false, addressError: 'start it with --addr-public' }),
		})
		const dialog = await openDialog()
		expect(await dialog.findByText('start it with --addr-public')).toBeInTheDocument()
		fill(dialog, 'laptop')
		expect(create(dialog)).toBeDisabled()
	})

	it('warns about an address only the hub itself can reach', async () => {
		renderPage({ 'GET /api/v1/invites': () => jsonResponse({ invites: [], address: '127.0.0.1:7777', loopback: true }) })
		const dialog = await openDialog()
		expect(await dialog.findByText(/only works on the hub itself/)).toBeInTheDocument()
	})

	it('keeps the command on screen when the machine list then fails to load', async () => {
		renderPage({
			'GET /api/v1/invites': inTurn(
				() => jsonResponse({ invites: [], ...target }),
				() => jsonResponse({ error: 'internal error' }, 500),
			),
			'POST /api/v1/invites': () => jsonResponse({ code: CODE, invite: laptop }, 201),
		})
		const dialog = await openDialog()
		fill(dialog, 'laptop')
		fireEvent.click(create(dialog))
		await screen.findByText(`envmgr join ${CODE}`)
		await screen.findByText(/Open invites could not be loaded/)
		expect(screen.getByText(`envmgr join ${CODE}`)).toBeInTheDocument()
	})

	it('cancels an open invite after a question', async () => {
		renderPage({
			'GET /api/v1/invites': inTurn(
				() => jsonResponse({ invites: [laptop], ...target }),
				() => jsonResponse({ invites: [], ...target }),
			),
			'DELETE /api/v1/invites/laptop': () => jsonResponse({ ok: true }),
		})
		fireEvent.click(await screen.findByRole('button', { name: 'Cancel the invite for laptop' }))
		const question = within(await screen.findByRole('dialog'))
		expect(callsTo('DELETE /api/v1/invites/laptop')).toHaveLength(0)
		fireEvent.click(question.getByRole('button', { name: 'Cancel invite' }))
		await waitFor(() => expect(screen.queryByText('Open invites')).not.toBeInTheDocument())
		expect(callsTo('DELETE /api/v1/invites/laptop')).toHaveLength(1)
	})

	it('shows why a cancel failed, and Refresh finds the machine that joined', async () => {
		renderPage({
			'GET /api/v1/machines': inTurn(
				() => jsonResponse({ machines: [] }),
				() => jsonResponse({ machines: [enrolled] }),
			),
			'GET /api/v1/invites': inTurn(
				() => jsonResponse({ invites: [laptop], ...target }),
				() => jsonResponse({ invites: [], ...target }),
			),
			'DELETE /api/v1/invites/laptop': () => jsonResponse({ error: 'this invite was already used, cancelled or has expired' }, 404),
		})
		fireEvent.click(await screen.findByRole('button', { name: 'Cancel the invite for laptop' }))
		fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel invite' }))
		expect(await screen.findByText('this invite was already used, cancelled or has expired')).toBeInTheDocument()
		expect(await screen.findByText('1 online')).toBeInTheDocument()
	})
})
