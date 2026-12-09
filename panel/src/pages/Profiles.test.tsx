import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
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
})
