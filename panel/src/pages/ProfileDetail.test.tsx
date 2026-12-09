import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { ProfileDetail, REVEAL_VISIBLE_MS } from './ProfileDetail'
import { callsTo, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

// GET /api/v1/profiles/{name} exactly as the hub writes it: varNames comes
// from the child's inventory as uploaded, so a Go nil slice arrives as null.
const profileBody = {
	name: 'dev',
	instances: [
		{ machine: 'laptop', varNames: ['API_KEY', 'EMPTY_VAR'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
		{ machine: 'old-box', varNames: null, hostsEntryCount: 2, remoteWritten: true, hasReferences: false, locked: false },
	],
}

function renderDetail(routes: Record<string, RouteHandler>) {
	routeFetch({ 'GET /api/v1/profiles/dev': () => jsonResponse(profileBody), ...routes })
	return render(
		<MemoryRouter initialEntries={['/profiles/dev']}>
			<Routes>
				<Route path="/profiles/:name" element={<ProfileDetail />} />
			</Routes>
		</MemoryRouter>,
	)
}

// reveal runs the Reveal dialog for one variable and closes it again.
async function reveal(variable: string, value: string, machine = 'laptop') {
	fireEvent.click(screen.getByRole('button', { name: `Reveal ${variable} on ${machine}` }))
	const dialog = screen.getByRole('dialog')
	fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
	fireEvent.click(within(dialog).getByRole('button', { name: 'Reveal' }))
	if (value !== '') {
		await within(dialog).findByText(value)
	} else {
		await waitFor(() => {
			expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		})
	}
	fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
	await waitFor(() => {
		expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
	})
}

describe('ProfileDetail', () => {
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})

	it('renders every instance, one of them with a null variable list', async () => {
		renderDetail({})

		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(screen.getByText('old-box')).toBeInTheDocument()
		expect(screen.getByText('API_KEY')).toBeInTheDocument()
		expect(screen.getByText('EMPTY_VAR')).toBeInTheDocument()
		expect(screen.getByText('No variables')).toBeInTheDocument()
		expect(screen.getByText('2 hosts entries')).toBeInTheDocument()
		expect(screen.getAllByText(/••••••••/)).toHaveLength(2)
		expectUniqueControlNames()
	})

	it('reveals a value with the exact reveal body, and Hide masks it again', async () => {
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }) })
		await screen.findByText('API_KEY')

		await reveal('API_KEY', 'sk-test-123')

		expect(callsTo('POST /api/v1/profiles/dev/reveal')).toEqual([{ machine: 'laptop', variable: 'API_KEY', totpCode: '123456' }])
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Hide API_KEY on laptop' }))

		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		expect(screen.getAllByText(/••••••••/)).toHaveLength(2)
		expect(screen.getAllByRole('button', { name: /^Reveal / })).toHaveLength(2)
		expect(screen.getByRole('button', { name: 'Reveal API_KEY on laptop' })).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Reveal EMPTY_VAR on laptop' })).toBeInTheDocument()
	})

	it('shows an empty revealed value as empty, not as masked', async () => {
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: '' }) })
		await screen.findByText('EMPTY_VAR')

		await reveal('EMPTY_VAR', '')

		expect(screen.getByText('(empty)')).toBeInTheDocument()
		expect(screen.getAllByText(/••••••••/)).toHaveLength(1)
		expect(screen.getByRole('button', { name: 'Hide EMPTY_VAR on laptop' })).toBeInTheDocument()
	})

	it('names each variable control after its variable and machine, keeping the visible text', async () => {
		// The same variable on two machines: only the machine tells the
		// controls apart.
		renderDetail({
			'GET /api/v1/profiles/dev': () => jsonResponse({
				name: 'dev',
				instances: [
					{ machine: 'laptop', varNames: ['API_KEY'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
					{ machine: 'desktop', varNames: ['API_KEY'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
				],
			}),
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
		})
		await screen.findByText('desktop')

		for (const machine of ['laptop', 'desktop']) {
			expect(screen.getByRole('button', { name: `Reveal API_KEY on ${machine}` })).toHaveTextContent(/^Reveal$/)
			expect(screen.getByRole('button', { name: `Unset API_KEY on ${machine}` })).toHaveTextContent(/^Unset$/)
		}

		await reveal('API_KEY', 'sk-test-123', 'desktop')

		expect(callsTo('POST /api/v1/profiles/dev/reveal')).toEqual([{ machine: 'desktop', variable: 'API_KEY', totpCode: '123456' }])
		expect(screen.getByRole('button', { name: 'Hide API_KEY on desktop' })).toHaveTextContent(/^Hide$/)
		expect(screen.getByRole('button', { name: 'Reveal API_KEY on laptop' })).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Reveal API_KEY on desktop' })).not.toBeInTheDocument()
	})

	it('drops revealed values after a write and reloads the profile', async () => {
		renderDetail({
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))

		await waitFor(() => {
			expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		})
		expect(callsTo('POST /api/v1/machines/laptop/profiles/dev/unset')).toEqual([{ variable: 'EMPTY_VAR' }])
		await waitFor(() => {
			expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(2)
		})
	})

	it('drops revealed values after a failed write too, and shows the error', async () => {
		renderDetail({
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')

		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))

		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
	})

	it('drops revealed values after a successful set, and reloads the profile', async () => {
		renderDetail({
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()
		expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(1)

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'API_KEY' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'sk-rotated' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))

		// The value just changed: the revealed one is stale, so it is dropped
		// and the profile read again.
		await waitFor(() => {
			expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		})
		expect(callsTo('POST /api/v1/machines/laptop/profiles/dev/set')).toEqual([{ variable: 'API_KEY', value: 'sk-rotated' }])
		await waitFor(() => {
			expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(2)
		})
		expect(screen.getAllByText(/••••••••/)).toHaveLength(2)
	})

	it('names each machine\'s Set variable and Delete profile buttons after the machine, keeping the visible text', async () => {
		renderDetail({ 'DELETE /api/v1/machines/old-box/profiles/dev': () => jsonResponse({ ok: true }) })
		await screen.findByText('old-box')

		for (const machine of ['laptop', 'old-box']) {
			expect(screen.getByRole('button', { name: `Set variable on ${machine}` })).toHaveTextContent(/^Set variable$/)
			expect(screen.getByRole('button', { name: `Delete profile on ${machine}` })).toHaveTextContent(/^Delete profile$/)
		}

		// Each button acts on its own machine.
		fireEvent.click(screen.getByRole('button', { name: 'Set variable on old-box' }))
		expect(screen.getByRole('dialog', { name: 'Set variable on old-box' })).toBeInTheDocument()
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on old-box' }))
		const confirm = screen.getByRole('dialog')
		expect(within(confirm).getByText(/Delete this profile on old-box\?/)).toBeInTheDocument()
		fireEvent.click(within(confirm).getByRole('button', { name: 'Delete profile' }))

		await waitFor(() => {
			expect(callsTo('DELETE /api/v1/machines/old-box/profiles/dev')).toHaveLength(1)
		})
	})

	it('drops revealed values after a failed set too, and reloads the profile', async () => {
		renderDetail({
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'API_KEY' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'sk-rotated' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))

		// The dialog stays with the error, but the timed-out write may still
		// have changed the value: the revealed one is dropped and the profile
		// read again.
		expect(await within(dialog).findByText('agent did not answer in time')).toBeInTheDocument()
		await waitFor(() => {
			expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		})
		expect(callsTo('POST /api/v1/machines/laptop/profiles/dev/set')).toEqual([{ variable: 'API_KEY', value: 'sk-rotated' }])
		await waitFor(() => {
			expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(2)
		})
		expect(screen.getByRole('dialog')).toBeInTheDocument()
	})

	it('closes the Set variable dialog after a successful set: the typed value leaves the page and the profile is read again', async () => {
		renderDetail({ 'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }) })
		await screen.findByText('API_KEY')
		expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(1)

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog', { name: 'Set variable on laptop' })
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'API_KEY' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'sk-rotated' } })
		expect(screen.getByDisplayValue('sk-rotated')).toBeInTheDocument()
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))

		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		// The value typed in the plain-text field is nowhere on the page.
		expect(screen.queryByDisplayValue('sk-rotated')).not.toBeInTheDocument()
		expect(document.body).not.toHaveTextContent('sk-rotated')
		expect(callsTo('POST /api/v1/machines/laptop/profiles/dev/set')).toEqual([{ variable: 'API_KEY', value: 'sk-rotated' }])
		await waitFor(() => {
			expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(2)
		})
		// The page says what was set, never the value.
		expect(screen.getByRole('alert')).toHaveTextContent('API_KEY set on laptop.')
		expectUniqueControlNames()

		fireEvent.click(screen.getByRole('button', { name: 'Close' }))
		expect(screen.queryByText('API_KEY set on laptop.')).not.toBeInTheDocument()
	})

	it('keeps the Set variable dialog open with its error and the typed value after a failed set', async () => {
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog', { name: 'Set variable on laptop' })
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'API_KEY' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'sk-rotated' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))

		expect(await within(dialog).findByText('agent did not answer in time')).toBeInTheDocument()
		await waitFor(() => {
			expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(2)
		})
		// Another try needs no retyping, and nothing claims the set worked.
		expect(screen.getByRole('dialog', { name: 'Set variable on laptop' })).toBe(dialog)
		expect(within(dialog).getByLabelText('Variable')).toHaveValue('API_KEY')
		expect(within(dialog).getByLabelText('Value')).toHaveValue('sk-rotated')
		expect(screen.queryByText(/set on laptop/)).not.toBeInTheDocument()
	})

	it('takes the set notice off the page when another write starts', async () => {
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'NEW_VAR' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))
		expect(await screen.findByText('NEW_VAR set on laptop.')).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))

		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		expect(screen.queryByText('NEW_VAR set on laptop.')).not.toBeInTheDocument()
		expect(screen.getAllByRole('alert')).toHaveLength(1)
	})

	it('gives every control on each of its screens a name of its own, dialogs included', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': () => jsonResponse({
				name: 'dev',
				instances: [
					{ machine: 'laptop', varNames: ['API_KEY', 'EMPTY_VAR'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
					{ machine: 'desktop', varNames: ['API_KEY'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
				],
			}),
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
			'POST /api/v1/machines/desktop/profiles/dev/unset': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('desktop')
		expectUniqueControlNames()

		await reveal('API_KEY', 'sk-test-123', 'desktop')
		expectUniqueControlNames()

		fireEvent.click(screen.getByRole('button', { name: 'Reveal API_KEY on laptop' }))
		expectUniqueControlNames()
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on desktop' }))
		expectUniqueControlNames()
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on desktop' }))
		expectUniqueControlNames()
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on desktop' }))
		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('masks a revealed value again after a while', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }) })
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		act(() => {
			vi.advanceTimersByTime(REVEAL_VISIBLE_MS)
		})

		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
	})
})
