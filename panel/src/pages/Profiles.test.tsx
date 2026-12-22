import { describe, it, expect, vi, afterEach } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { Profiles } from './Profiles'
import { jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

// GET /api/v1/profiles as the hub writes it, sorted by machine then name.
// varNames is the child's list as uploaded, so it can be null; a profile
// with secret references is locked and lists no names.
const profilesBody = {
	profiles: [
		{ machine: 'laptop', name: 'dev', varNames: null, hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
		{ machine: 'laptop', name: 'vault', varNames: [], hostsEntryCount: 0, remoteWritten: false, hasReferences: true, locked: true },
		{ machine: 'old-box', name: 'dev', varNames: ['API_URL', 'API_KEY'], hostsEntryCount: 1, remoteWritten: true, hasReferences: false, locked: false },
	],
}

describe('Profiles', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('lists profiles across machines when a machine sent a null variable list', async () => {
		routeFetch({ 'GET /api/v1/profiles': () => jsonResponse(profilesBody) })

		render(
			<MemoryRouter initialEntries={['/profiles']}>
				<Profiles />
			</MemoryRouter>,
		)

		const devRow = await screen.findByRole('row', { name: /^dev / })
		expect(within(devRow).getByText('laptop, old-box')).toBeInTheDocument()
		expect(within(devRow).getByText('2')).toBeInTheDocument()

		const vaultRow = screen.getByRole('row', { name: /^vault / })
		expect(within(vaultRow).getByText('0')).toBeInTheDocument()
		expect(within(vaultRow).getByText('🔒')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('shows the config-server source badge of each machine, the parent mark and a dropped block', async () => {
		const config = { type: 'config-server', server: 'https://config.example.com', app: 'billing', env: 'dev', setBy: 'parent', needsAccept: true, keyState: 'missing', remoteCount: 0, remoteNames: [], noCache: true }
		routeFetch({
			'GET /api/v1/profiles': () =>
				jsonResponse({
					profiles: [
						{ ...profilesBody.profiles[0], config },
						{ ...profilesBody.profiles[1], config: { ...config, setBy: 'local', needsAccept: undefined, keyState: 'stored', remoteNames: [] } },
						{ ...profilesBody.profiles[2], configInvalid: true },
					],
				}),
		})
		render(
			<MemoryRouter initialEntries={['/profiles']}>
				<Profiles />
			</MemoryRouter>,
		)

		const devRow = await screen.findByRole('row', { name: /^dev / })
		expect(within(devRow).getByRole('img', { name: 'config-server source: billing/dev on https://config.example.com' })).toBeInTheDocument()
		expect(within(devRow).getByText('set by parent')).toBeInTheDocument()
		expect(within(devRow).getByText('invalid config-server summary')).toBeInTheDocument()
		const vaultRow = screen.getByRole('row', { name: /^vault / })
		expect(within(vaultRow).getByText('billing/dev')).toBeInTheDocument()
		expect(within(vaultRow).queryByText('set by parent')).not.toBeInTheDocument()
		expect(screen.getByRole('columnheader', { name: 'Source' })).toBeInTheDocument()
	})

	it('opens a profile from a link on its name, which the keyboard reaches', async () => {
		routeFetch({ 'GET /api/v1/profiles': () => jsonResponse(profilesBody) })
		render(
			<MemoryRouter initialEntries={['/profiles']}>
				<Routes>
					<Route path="/profiles" element={<Profiles />} />
					<Route path="/profiles/:name" element={<LocationProbe />} />
				</Routes>
			</MemoryRouter>,
		)

		const link = await screen.findByRole('link', { name: 'dev' })
		expect(within(screen.getByRole('row', { name: /^dev / })).getByRole('link')).toBe(link)
		expect(link).toHaveAttribute('href', '/profiles/dev')
		expect(screen.getByRole('link', { name: 'vault' })).toHaveAttribute('href', '/profiles/vault')
		link.focus()
		expect(link).toHaveFocus()

		fireEvent.click(link)
		expect(await screen.findByTestId('location')).toHaveTextContent(/^\/profiles\/dev$/)
	})
})

// LocationProbe shows where the router went.
function LocationProbe() {
	const location = useLocation()
	return <div data-testid="location">{location.pathname + location.search}</div>
}
