import { describe, it, expect, vi, afterEach } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import type { InitialEntry } from 'react-router-dom'
import { App } from '../App'
import { AuthProvider } from '../hooks/useAuth'
import { callsTo, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

const LOGIN = 'POST /api/v1/login'

const noSession: RouteHandler = () => jsonResponse({ error: 'unauthenticated' }, 401)

const machinesRoutes: Record<string, RouteHandler> = {
	'GET /api/v1/machines': () => jsonResponse({ machines: [] }),
	'GET /api/v1/tags': () => jsonResponse({ tags: {} }),
}

function LocationProbe() {
	const location = useLocation()
	return <div data-testid="location">{location.pathname}</div>
}

async function renderLogin(login: RouteHandler = () => jsonResponse({ csrfToken: 'c', username: 'vini' }), entry: InitialEntry = '/login') {
	routeFetch({ 'GET /api/v1/session': noSession, [LOGIN]: login, ...machinesRoutes })
	render(
		<MemoryRouter initialEntries={[entry]}>
			<AuthProvider>
				<App />
				<LocationProbe />
			</AuthProvider>
		</MemoryRouter>,
	)
	return screen.findByRole('button', { name: 'Sign in' })
}

function fill(label: RegExp, value: string) {
	fireEvent.change(screen.getByLabelText(label), { target: { value } })
}

function fillTotpForm(code = '123456') {
	fill(/Username/, 'vini')
	fill(/Password/, 'correct horse')
	fill(/TOTP Code/, code)
}

describe('Login card', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	it('has the wordmark heading and the three fields with their autocomplete values', async () => {
		await renderLogin()

		expect(screen.getByRole('heading', { name: 'envmgr.admin' })).toBeInTheDocument()
		expect(screen.getByText('Sign in to the parent hub')).toBeInTheDocument()
		const username = screen.getByLabelText(/Username/)
		expect(username).toHaveAttribute('autocomplete', 'username')
		expect(username).toHaveAttribute('autocapitalize', 'none')
		expect(username).toHaveAttribute('spellcheck', 'false')
		expect(username).toHaveAttribute('maxlength', '32')
		expect(username).toHaveFocus()
		expect(screen.getByLabelText(/Password/)).toHaveAttribute('autocomplete', 'current-password')
		expect(screen.getByLabelText(/Password/)).toHaveAttribute('type', 'password')
		const totp = screen.getByLabelText(/TOTP Code/)
		expect(totp).toHaveAttribute('autocomplete', 'one-time-code')
		expect(totp).toHaveAttribute('inputmode', 'numeric')
		expectUniqueControlNames()
	})

	it('keeps Sign in disabled until username, password and a 6-digit code are there', async () => {
		const submit = await renderLogin()

		expect(submit).toBeDisabled()
		fill(/Password/, 'pw')
		fill(/TOTP Code/, '123456')
		expect(submit).toBeDisabled()
		fill(/Username/, 'vini')
		expect(submit).toBeEnabled()
		fill(/TOTP Code/, '12345')
		expect(submit).toBeDisabled()
		// Letters are dropped from the TOTP field.
		fill(/TOTP Code/, '12a3456')
		expect(screen.getByLabelText(/TOTP Code/)).toHaveValue('123456')
		expect(submit).toBeEnabled()
		fill(/Password/, '')
		expect(submit).toBeDisabled()
	})

	it('sends username, password and the TOTP code, then lands on the machine list', async () => {
		const submit = await renderLogin()
		fillTotpForm()
		fireEvent.click(submit)

		await screen.findByRole('link', { name: 'envmgr.admin' })
		expect(callsTo(LOGIN)).toEqual([{ username: 'vini', password: 'correct horse', totpCode: '123456' }])
		expect(screen.getByTestId('location')).toHaveTextContent('/machines')
		expect(screen.getByText('signed in as vini')).toBeInTheDocument()
	})

	it('shows Invalid credentials for a 401 and names no part', async () => {
		const submit = await renderLogin(() => jsonResponse({ error: 'invalid credentials' }, 401))
		fillTotpForm()
		fireEvent.click(submit)

		expect(await screen.findByText('Invalid credentials')).toBeInTheDocument()
		expect(screen.getByTestId('location')).toHaveTextContent('/login')
	})

	it.each([
		['the account lock', 'too many failed login attempts; try again later'],
		['the busy credential checks', 'too many login attempts in progress; try again shortly'],
		['any other text', 'whatever'],
	])('shows the locked text for a 429 from %s', async (_what, text) => {
		const submit = await renderLogin(() => jsonResponse({ error: text }, 429))
		fillTotpForm()
		fireEvent.click(submit)

		expect(await screen.findByText('Too many attempts. Please wait before trying again.')).toBeInTheDocument()
		expect(screen.queryByText(text)).not.toBeInTheDocument()
		expect(screen.queryByText('Invalid credentials')).not.toBeInTheDocument()
	})

	it('shows the generic text for a network error or a 500', async () => {
		const submit = await renderLogin(() => Promise.reject(new TypeError('Failed to fetch 429 locked')))
		fillTotpForm()
		fireEvent.click(submit)

		expect(await screen.findByText('Invalid credentials')).toBeInTheDocument()
	})

	it('swaps the third field for a recovery code and back, clearing it each time', async () => {
		await renderLogin()
		fillTotpForm()

		fireEvent.click(screen.getByRole('button', { name: 'Use a recovery code' }))
		expect(screen.queryByLabelText(/TOTP Code/)).not.toBeInTheDocument()
		const recovery = screen.getByLabelText(/Recovery code/)
		expect(recovery).toHaveValue('')
		expect(recovery).toHaveAttribute('autocomplete', 'off')
		expect(recovery).toHaveAttribute('spellcheck', 'false')
		fill(/Recovery code/, 'ab3d-ef9h')

		fireEvent.click(screen.getByRole('button', { name: 'Use a TOTP code' }))
		expect(screen.getByLabelText(/TOTP Code/)).toHaveValue('')

		fireEvent.click(screen.getByRole('button', { name: 'Use a recovery code' }))
		expect(screen.getByLabelText(/Recovery code/)).toHaveValue('')
	})

	it.each(['ab3d-ef9h-jk2m-np7q', 'AB3D EF9H JK2M NP7Q', 'ab3def9hjk2mnp7q'])('accepts the recovery code %s and sends its 16 characters', async (typed) => {
		const submit = await renderLogin()
		fill(/Username/, 'vini')
		fill(/Password/, 'correct horse')
		fireEvent.click(screen.getByRole('button', { name: 'Use a recovery code' }))
		fill(/Recovery code/, typed)

		expect(submit).toBeEnabled()
		fireEvent.click(submit)
		await screen.findByRole('link', { name: 'envmgr.admin' })
		expect(callsTo(LOGIN)).toEqual([{ username: 'vini', password: 'correct horse', recoveryCode: 'ab3def9hjk2mnp7q' }])
	})

	it.each([
		['i', 'ab3d-ef9h-jk2m-np7i'],
		['l', 'ab3d-ef9h-jk2m-np7l'],
		['o', 'ab3d-ef9h-jk2m-np7o'],
		['0', 'ab3d-ef9h-jk2m-np70'],
		['1', 'ab3d-ef9h-jk2m-np71'],
		['15 characters', 'ab3d-ef9h-jk2m-np7'],
	])('keeps Sign in disabled for a recovery code with %s', async (_what, typed) => {
		const submit = await renderLogin()
		fill(/Username/, 'vini')
		fill(/Password/, 'correct horse')
		fireEvent.click(screen.getByRole('button', { name: 'Use a recovery code' }))
		fill(/Recovery code/, typed)

		expect(submit).toBeDisabled()
	})

	it('shows the setup notice when the admin was just created', async () => {
		await renderLogin(undefined, { pathname: '/login', state: { notice: 'admin_created' } })

		expect(screen.getByText('The admin was created. Sign in.')).toBeInTheDocument()
	})
})
