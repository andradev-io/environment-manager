import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { ProfileDetail, REVEAL_VISIBLE_MS } from './ProfileDetail'
import { callsTo, deferred, inTurn, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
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

// The hub builds the page from the inventory each machine uploads after it
// answered a write, so a read right after a write may still be the old one.
// oldRead is such a read: the variables as before, with laptop's hosts
// count changed so a test can see that the read has arrived.
function oldRead(hostsEntryCount: number) {
	return {
		...profileBody,
		instances: [{ ...profileBody.instances[0], hostsEntryCount }, profileBody.instances[1]],
	}
}

// laptopRead is a read in which laptop holds varNames (old-box as before).
function laptopRead(varNames: string[], hostsEntryCount: number) {
	return {
		...profileBody,
		instances: [{ ...profileBody.instances[0], varNames, hostsEntryCount }, profileBody.instances[1]],
	}
}

function renderDetail(routes: Record<string, RouteHandler>) {
	// The machine list decides what the config-server source cards offer
	// (phase G); these machines hold no config allowance.
	routeFetch({
		'GET /api/v1/profiles/dev': () => jsonResponse(profileBody),
		'GET /api/v1/machines': () => jsonResponse({ machines: [] }),
		...routes,
	})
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

		fireEvent.click(screen.getByRole('button', { name: 'Close write notice' }))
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

		// The page stays hidden from role queries until the dialog has closed.
		fireEvent.click(await screen.findByRole('button', { name: 'Unset API_KEY on laptop' }))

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

	it('lists a set variable right after the hub answers, while the hub still reads the old inventory', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(() => jsonResponse(profileBody), () => jsonResponse(oldRead(3))),
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('API_KEY')

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'NEW_VAR' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'v' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))

		expect(await screen.findByText('NEW_VAR set on laptop.')).toBeInTheDocument()
		// The read after the write (still the old inventory) does not take it
		// off again.
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(await screen.findByRole('button', { name: 'Unset NEW_VAR on laptop' })).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Reveal NEW_VAR on laptop' })).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: /NEW_VAR on old-box/ })).not.toBeInTheDocument()
		// Listed in the hub's (sorted) order.
		const names = screen.getAllByRole('button', { name: /^Unset .* on laptop$/ }).map((b) => b.getAttribute('aria-label'))
		expect(names).toEqual(['Unset API_KEY on laptop', 'Unset EMPTY_VAR on laptop', 'Unset NEW_VAR on laptop'])
	})

	it('takes an unset variable off right after the hub answers, and says what was unset', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(() => jsonResponse(profileBody), () => jsonResponse(oldRead(3))),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('API_KEY')

		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))

		expect(await screen.findByRole('alert')).toHaveTextContent('EMPTY_VAR unset on laptop.')
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(screen.queryByText('EMPTY_VAR')).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Unset EMPTY_VAR on laptop' })).not.toBeInTheDocument()
		expect(screen.getByText('API_KEY')).toBeInTheDocument()
		expect(callsTo('POST /api/v1/machines/laptop/profiles/dev/unset')).toEqual([{ variable: 'EMPTY_VAR' }])
	})

	it('takes a machine off right after the hub answers its delete, and says so', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(() => jsonResponse(profileBody), () => jsonResponse(oldRead(3))),
			'DELETE /api/v1/machines/old-box/profiles/dev': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('old-box')

		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on old-box' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete profile' }))

		expect(await screen.findByRole('alert')).toHaveTextContent('Profile dev deleted on old-box.')
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(screen.queryByRole('heading', { name: 'old-box' })).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Delete profile on old-box' })).not.toBeInTheDocument()
		expect(screen.getByRole('heading', { name: 'laptop' })).toBeInTheDocument()
	})

	it('shows a profile deleted on its last machine as on no machine, also when the next read finds it gone', async () => {
		const single = { name: 'dev', instances: [profileBody.instances[0]] }
		const gone = deferred()
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(() => jsonResponse(single), gone.handler),
			'DELETE /api/v1/machines/laptop/profiles/dev': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('laptop')

		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on laptop' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete profile' }))
		expect(await screen.findByText('Profile dev is on no machine now.')).toBeInTheDocument()

		// The hub answers 404 once no machine holds the profile.
		await waitFor(() => {
			expect(callsTo('GET /api/v1/profiles/dev')).toHaveLength(2)
		})
		await act(async () => {
			gone.answer(jsonResponse({ error: 'profile not found' }, 404))
		})

		expect(screen.getByText('Profile dev is on no machine now.')).toBeInTheDocument()
		expect(screen.getByRole('alert')).toHaveTextContent('Profile dev deleted on laptop.')
		expect(screen.queryByText('profile not found')).not.toBeInTheDocument()
	})

	it('follows the hub again once a read shows the write, later changes made elsewhere included', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(
				() => jsonResponse(profileBody),
				// The new inventory: EMPTY_VAR is gone.
				() => jsonResponse(laptopRead(['API_KEY'], 3)),
				// Later, someone set EMPTY_VAR again on the machine.
				() => jsonResponse(laptopRead(['API_KEY', 'EMPTY_VAR'], 4)),
			),
			'POST /api/v1/machines/laptop/profiles/dev/unset': (init) => (JSON.parse(init?.body as string).variable === 'EMPTY_VAR'
				? jsonResponse({ ok: true })
				: jsonResponse({ error: 'agent is offline' }, 409)),
		})
		await screen.findByText('API_KEY')

		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(screen.queryByText('EMPTY_VAR')).not.toBeInTheDocument()

		// Another write reads the profile again: the hub's view shows EMPTY_VAR.
		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))
		expect(await screen.findByText('4 hosts entries')).toBeInTheDocument()
		expect(screen.getByText('EMPTY_VAR')).toBeInTheDocument()
		expect(screen.getByText('API_KEY')).toBeInTheDocument()
	})

	it('lays nothing over the hub\'s view of a variable after a failed write there: it may or may not have landed', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(
				() => jsonResponse(profileBody),
				() => jsonResponse(oldRead(3)),
				() => jsonResponse(oldRead(4)),
			),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ ok: true }),
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(screen.queryByText('EMPTY_VAR')).not.toBeInTheDocument()

		// Setting it again times out: the page shows what the hub reads.
		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'EMPTY_VAR' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))
		expect(await within(dialog).findByText('agent did not answer in time')).toBeInTheDocument()

		expect(await screen.findByText('4 hosts entries')).toBeInTheDocument()
		expect(screen.getByText('EMPTY_VAR')).toBeInTheDocument()
	})

	it('drops a confirmed set from the page when an unset of that variable then fails: the page follows the hub\'s read', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(
				() => jsonResponse(profileBody),
				() => jsonResponse(oldRead(3)),
				() => jsonResponse(oldRead(4)),
			),
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'NEW_VAR' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'v' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(await screen.findByRole('button', { name: 'Unset NEW_VAR on laptop' })).toBeInTheDocument()

		// The unset times out: it may or may not have landed, so the set laid
		// over the reads goes and the page shows what the hub reads.
		fireEvent.click(screen.getByRole('button', { name: 'Unset NEW_VAR on laptop' }))
		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		expect(await screen.findByText('4 hosts entries')).toBeInTheDocument()
		expect(screen.queryByText('NEW_VAR')).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Unset NEW_VAR on laptop' })).not.toBeInTheDocument()
		expect(screen.getByText('API_KEY')).toBeInTheDocument()
	})

	it('drops the confirmed writes on a machine from the page when a delete there then fails: the page follows the hub\'s read', async () => {
		renderDetail({
			'GET /api/v1/profiles/dev': inTurn(
				() => jsonResponse(profileBody),
				() => jsonResponse(oldRead(3)),
				() => jsonResponse(oldRead(4)),
			),
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }),
			'DELETE /api/v1/machines/laptop/profiles/dev': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'NEW_VAR' } })
		fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'v' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))
		expect(await screen.findByText('3 hosts entries')).toBeInTheDocument()
		expect(await screen.findByRole('button', { name: 'Unset NEW_VAR on laptop' })).toBeInTheDocument()

		// The delete times out: the machine's card stays as the hub reads it,
		// without the set laid over it.
		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on laptop' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete profile' }))
		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		expect(await screen.findByText('4 hosts entries')).toBeInTheDocument()
		expect(screen.getByRole('heading', { name: 'laptop' })).toBeInTheDocument()
		expect(screen.queryByText('NEW_VAR')).not.toBeInTheDocument()
		expect(screen.getByText('API_KEY')).toBeInTheDocument()
	})

	it('keeps each Unset button off until its own write is answered', async () => {
		const first = deferred()
		const second = deferred()
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/unset': (init) => (JSON.parse(init?.body as string).variable === 'API_KEY'
				? first.handler(init)
				: second.handler(init)),
		})
		await screen.findByText('API_KEY')

		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))
		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))
		expect(screen.getByRole('button', { name: 'Unset API_KEY on laptop' })).toBeDisabled()
		expect(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' })).toBeDisabled()

		await act(async () => {
			second.answer(jsonResponse({ error: 'agent is offline' }, 409))
		})
		expect(await screen.findByText('agent is offline')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' })).toBeEnabled()
		expect(screen.getByRole('button', { name: 'Unset API_KEY on laptop' })).toBeDisabled()

		await act(async () => {
			first.answer(jsonResponse({ ok: true }))
		})
		expect(screen.queryByRole('button', { name: 'Unset API_KEY on laptop' })).not.toBeInTheDocument()
		expect(callsTo('POST /api/v1/machines/laptop/profiles/dev/unset')).toEqual([{ variable: 'API_KEY' }, { variable: 'EMPTY_VAR' }])
	})

	it('names the close buttons of a write error and a write notice apart when both show', async () => {
		// Two unsets at once: one fails, the other works.
		const first = deferred()
		const second = deferred()
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/unset': (init) => (JSON.parse(init?.body as string).variable === 'API_KEY'
				? first.handler(init)
				: second.handler(init)),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))
		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))
		await act(async () => {
			first.answer(jsonResponse({ error: 'agent is offline' }, 409))
		})
		await act(async () => {
			second.answer(jsonResponse({ ok: true }))
		})

		// The error of one write stays next to the notice of the other.
		expect(screen.getByText('agent is offline')).toBeInTheDocument()
		expect(screen.getByText('EMPTY_VAR unset on laptop.')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Close write error' })).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Close write notice' })).toBeInTheDocument()
		expectUniqueControlNames()

		// Each closes its own message.
		fireEvent.click(screen.getByRole('button', { name: 'Close write error' }))
		expect(screen.queryByText('agent is offline')).not.toBeInTheDocument()
		expect(screen.getByText('EMPTY_VAR unset on laptop.')).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Close write notice' }))
		expect(screen.queryByRole('alert')).not.toBeInTheDocument()
	})

	it('keeps an error that arrives while the Set variable dialog is open next to the set notice', async () => {
		const unset = deferred()
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/unset': unset.handler,
			'POST /api/v1/machines/laptop/profiles/dev/set': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))
		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		const dialog = screen.getByRole('dialog')
		await act(async () => {
			unset.answer(jsonResponse({ error: 'agent is offline' }, 409))
		})
		fireEvent.change(within(dialog).getByLabelText('Variable'), { target: { value: 'NEW_VAR' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }))

		expect(await screen.findByText('NEW_VAR set on laptop.')).toBeInTheDocument()
		expect(screen.getByText('agent is offline')).toBeInTheDocument()
	})

	it('takes the last write\'s message off the page when the Set variable dialog opens', async () => {
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ error: 'agent is offline' }, 409),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Unset API_KEY on laptop' }))
		expect(await screen.findByText('agent is offline')).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Set variable on laptop' }))
		expect(screen.queryByText('agent is offline')).not.toBeInTheDocument()

		// Cancelling the dialog does not bring it back.
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		expect(screen.queryByRole('alert')).not.toBeInTheDocument()
	})

	it('takes the last write\'s message off when a delete is confirmed, not before, and closes the confirmation after its answer', async () => {
		renderDetail({
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ ok: true }),
			'DELETE /api/v1/machines/old-box/profiles/dev': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Unset EMPTY_VAR on laptop' }))
		expect(await screen.findByText('EMPTY_VAR unset on laptop.')).toBeInTheDocument()

		// Opening and cancelling the confirmation starts no write.
		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on old-box' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		expect(screen.getByText('EMPTY_VAR unset on laptop.')).toBeInTheDocument()

		// Confirming clears it; the failed delete's error replaces it and the
		// confirmation closes.
		fireEvent.click(screen.getByRole('button', { name: 'Delete profile on old-box' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete profile' }))
		expect(screen.queryByText('EMPTY_VAR unset on laptop.')).not.toBeInTheDocument()
		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		expect(screen.getAllByRole('alert')).toHaveLength(1)
		// The machine whose delete failed stays, as the hub reads it.
		expect(screen.getByRole('heading', { name: 'old-box' })).toBeInTheDocument()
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

	// revealRoute answers each reveal with the value of its variable.
	const revealRoute = (init?: RequestInit) => jsonResponse({ value: JSON.parse(init?.body as string).variable === 'API_KEY' ? 'sk-test-123' : '' })

	it('masks each revealed value two minutes after its own reveal, also when another one is revealed later', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': revealRoute })
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')

		act(() => {
			vi.advanceTimersByTime(100_000)
		})
		await reveal('EMPTY_VAR', '')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		// Two minutes after API_KEY's reveal: API_KEY is masked, EMPTY_VAR not yet.
		act(() => {
			vi.advanceTimersByTime(REVEAL_VISIBLE_MS - 100_000)
		})
		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Reveal API_KEY on laptop' })).toBeInTheDocument()
		expect(screen.getByText('(empty)')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Hide EMPTY_VAR on laptop' })).toBeInTheDocument()

		// Two minutes after EMPTY_VAR's.
		act(() => {
			vi.advanceTimersByTime(100_000)
		})
		expect(screen.queryByText('(empty)')).not.toBeInTheDocument()
		expect(screen.getAllByText(/••••••••/)).toHaveLength(2)
	})

	it('does not keep a revealed value longer when another one is hidden', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': revealRoute })
		await screen.findByText('API_KEY')
		await reveal('API_KEY', 'sk-test-123')
		act(() => {
			vi.advanceTimersByTime(10_000)
		})
		await reveal('EMPTY_VAR', '')

		act(() => {
			vi.advanceTimersByTime(90_000)
		})
		fireEvent.click(screen.getByRole('button', { name: 'Hide EMPTY_VAR on laptop' }))
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		act(() => {
			vi.advanceTimersByTime(REVEAL_VISIBLE_MS - 100_000)
		})
		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
	})

	it('takes a revealed value out of a Reveal dialog left open, after the same two minutes', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': revealRoute })
		await screen.findByText('API_KEY')
		fireEvent.click(screen.getByRole('button', { name: 'Reveal API_KEY on laptop' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Reveal' }))
		expect(await within(dialog).findByText('sk-test-123')).toBeInTheDocument()
		// Shown on the page too once the reveal's effects have run (the clock
		// counts from there), and the page's own timer is set.
		await waitFor(() => {
			expect(screen.getAllByText(/sk-test-123/)).toHaveLength(2)
		})
		await act(async () => {})

		act(() => {
			vi.advanceTimersByTime(REVEAL_VISIBLE_MS - 1_000)
		})
		expect(within(dialog).getByText('sk-test-123')).toBeInTheDocument()

		act(() => {
			vi.advanceTimersByTime(1_000)
		})

		// Neither the dialog nor the page shows it any more.
		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		expect(screen.getByRole('button', { name: 'Reveal API_KEY on laptop' })).toBeInTheDocument()
	})
})
