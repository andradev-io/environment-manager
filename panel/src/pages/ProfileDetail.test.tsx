import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { ProfileDetail, REVEAL_VISIBLE_MS } from './ProfileDetail'
import { callsTo, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'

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
async function reveal(index: number, value: string) {
	fireEvent.click(screen.getAllByRole('button', { name: 'Reveal' })[index])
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
	})

	it('reveals a value with the exact reveal body, and Hide masks it again', async () => {
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }) })
		await screen.findByText('API_KEY')

		await reveal(0, 'sk-test-123')

		expect(callsTo('POST /api/v1/profiles/dev/reveal')).toEqual([{ machine: 'laptop', variable: 'API_KEY', totpCode: '123456' }])
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Hide' }))

		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
		expect(screen.getAllByText(/••••••••/)).toHaveLength(2)
		expect(screen.getAllByRole('button', { name: 'Reveal' })).toHaveLength(2)
	})

	it('shows an empty revealed value as empty, not as masked', async () => {
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: '' }) })
		await screen.findByText('EMPTY_VAR')

		await reveal(1, '')

		expect(screen.getByText('(empty)')).toBeInTheDocument()
		expect(screen.getAllByText(/••••••••/)).toHaveLength(1)
		expect(screen.getByRole('button', { name: 'Hide' })).toBeInTheDocument()
	})

	it('drops revealed values after a write and reloads the profile', async () => {
		renderDetail({
			'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }),
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ ok: true }),
		})
		await screen.findByText('API_KEY')
		await reveal(0, 'sk-test-123')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		fireEvent.click(screen.getAllByRole('button', { name: 'Unset' })[1])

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
			'POST /api/v1/machines/laptop/profiles/dev/unset': () => jsonResponse({ error: 'machine laptop did not answer in time' }, 504),
		})
		await screen.findByText('API_KEY')
		await reveal(0, 'sk-test-123')

		fireEvent.click(screen.getAllByRole('button', { name: 'Unset' })[0])

		expect(await screen.findByText('machine laptop did not answer in time')).toBeInTheDocument()
		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
	})

	it('masks a revealed value again after a while', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		renderDetail({ 'POST /api/v1/profiles/dev/reveal': () => jsonResponse({ value: 'sk-test-123' }) })
		await screen.findByText('API_KEY')
		await reveal(0, 'sk-test-123')
		expect(screen.getByText(/sk-test-123/)).toBeInTheDocument()

		act(() => {
			vi.advanceTimersByTime(REVEAL_VISIBLE_MS)
		})

		expect(screen.queryByText(/sk-test-123/)).not.toBeInTheDocument()
	})
})
