import { describe, it, expect, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { ThemeProvider } from '@mui/material'
import { AuthContext } from '../../hooks/AuthContext'
import type { AuthState } from '../../hooks/AuthContext'
import { theme } from '../../theme'
import { Shell } from './Shell'

function authState(patch: Partial<AuthState> = {}): AuthState {
	return {
		status: 'authenticated',
		isAuthenticated: true,
		unreachable: false,
		username: 'vini',
		setupRequired: false,
		login: vi.fn(),
		logout: vi.fn(async () => undefined),
		adoptSession: vi.fn(),
		leaveSetup: vi.fn(),
		...patch,
	}
}

function renderShell(path: string, auth: AuthState = authState()) {
	return render(
		<ThemeProvider theme={theme}>
			<AuthContext.Provider value={auth}>
				<MemoryRouter initialEntries={[path]}>
					<Routes>
						<Route element={<Shell />}>
							<Route path="*" element={<p>page body</p>} />
						</Route>
					</Routes>
				</MemoryRouter>
			</AuthContext.Provider>
		</ThemeProvider>,
	)
}

const PILLS = ['Machines', 'Profiles', 'Audit', 'Templates', 'Config servers', 'Tokens', 'Webhooks']

describe('Shell header', () => {
	it('shows the wordmark as one link named envmgr.admin to /machines, with .admin in the accent colour', () => {
		renderShell('/audit')

		const links = screen.getAllByRole('link', { name: 'envmgr.admin' })
		expect(links).toHaveLength(1)
		expect(links[0]).toHaveAttribute('href', '/machines')
		const accent = within(links[0]).getByText('.admin')
		expect(accent.tagName).toBe('SPAN')
		expect(getComputedStyle(accent).color).toBe('rgb(180, 185, 107)')
	})

	it('has one Main nav landmark with the seven pills as links in visual order', () => {
		renderShell('/machines')

		const navs = screen.getAllByRole('navigation', { name: 'Main' })
		expect(navs).toHaveLength(1)
		const pills = within(navs[0]).getAllByRole('link')
		expect(pills.map((p) => p.textContent)).toEqual(PILLS)
		expect(pills.map((p) => p.getAttribute('href'))).toEqual(['/machines', '/profiles', '/audit', '/templates', '/config-servers', '/tokens', '/webhooks'])
		// No pill leaves the tab order.
		for (const pill of pills) {
			expect(pill).not.toHaveAttribute('tabindex', '-1')
		}
	})

	it.each([
		['/machines/x', 'Machines'],
		['/profiles/y', 'Profiles'],
		['/audit', 'Audit'],
		['/templates', 'Templates'],
		['/config-servers', 'Config servers'],
		['/tokens', 'Tokens'],
		['/webhooks', 'Webhooks'],
	])('on %s lights exactly the %s pill', (path, current) => {
		renderShell(path)

		const nav = screen.getByRole('navigation', { name: 'Main' })
		const lit = within(nav).getAllByRole('link').filter((p) => p.getAttribute('aria-current') === 'page')
		expect(lit).toHaveLength(1)
		expect(lit[0]).toHaveTextContent(current)
		expect(lit[0].className).toMatch(/MuiButton-contained/)
		for (const other of within(nav).getAllByRole('link').filter((p) => p !== lit[0])) {
			expect(other.className).toMatch(/MuiButton-outlined/)
			expect(other).not.toHaveAttribute('aria-current')
		}
	})

	it('does not light Machines for a path that only starts with its letters', () => {
		renderShell('/machinesx')

		const nav = screen.getByRole('navigation', { name: 'Main' })
		expect(within(nav).getAllByRole('link').filter((p) => p.hasAttribute('aria-current'))).toHaveLength(0)
	})

	it('shows one signed-in text, one Logout button and the page', () => {
		renderShell('/machines')

		expect(screen.getAllByText('signed in as vini')).toHaveLength(1)
		expect(screen.getAllByRole('button', { name: 'Logout' })).toHaveLength(1)
		expect(screen.getByRole('main')).toHaveTextContent('page body')
		expect(document.querySelectorAll('header')).toHaveLength(1)
	})

	it('shows no signed-in text when the hub named no username', () => {
		renderShell('/machines', authState({ username: undefined }))

		expect(screen.queryByText(/signed in as/)).not.toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Logout' })).toBeInTheDocument()
	})
})
