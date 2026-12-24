import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { Link, MemoryRouter, useLocation } from 'react-router-dom'
import { App } from '../App'
import { AuthProvider, useAuth } from './useAuth'
import { ApiError } from '../api/http'
import { sessionContent } from '../api/session'
import { callsTo, deferred, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

// The panel's login survives a reload: on load AuthProvider asks
// GET /api/v1/session once, and the routes follow its answer.

const SESSION = 'GET /api/v1/session'

const machinesRoutes: Record<string, RouteHandler> = {
	'GET /api/v1/machines': () => jsonResponse({
		machines: [{ name: 'laptop', role: 'rw', caps: [], enrolledAt: '2026-12-01T10:00:00Z', online: true }],
	}),
	'GET /api/v1/tags': () => jsonResponse({ tags: {} }),
}

const profilesRoutes: Record<string, RouteHandler> = {
	'GET /api/v1/profiles': () => jsonResponse({
		profiles: [{ machine: 'laptop', name: 'dev', varNames: ['API_URL'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false }],
	}),
}

const authenticated: RouteHandler = () => jsonResponse({ authenticated: true })
const noSession: RouteHandler = () => jsonResponse({ error: 'unauthenticated' }, 401)

// renderPanel loads the whole panel at path, as a reload or a bookmark does.
function renderPanel(path: string) {
	return render(
		<MemoryRouter initialEntries={[path]}>
			<AuthProvider>
				<App />
				<LocationProbe />
			</AuthProvider>
		</MemoryRouter>,
	)
}

function LocationProbe() {
	const location = useLocation()
	return <div data-testid="location">{location.pathname + location.search}</div>
}

async function findLoginForm(): Promise<HTMLElement> {
	return screen.findByRole('button', { name: 'Sign in' })
}

function stubLocation(): Location {
	const fakeLocation = { ...window.location, href: '' } as Location
	vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
	return fakeLocation
}

describe('AuthProvider session probe', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	it('lands a reload with a valid session on the page asked for, without a login', async () => {
		routeFetch({ [SESSION]: authenticated, ...profilesRoutes })

		renderPanel('/profiles?filter=dev')

		expect(await screen.findByRole('link', { name: 'dev' })).toBeInTheDocument()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/profiles\?filter=dev$/)
		expect(screen.queryByRole('button', { name: 'Sign in' })).not.toBeInTheDocument()
		expect(callsTo(SESSION)).toHaveLength(1)
		expect(callsTo('POST /api/v1/login')).toHaveLength(0)
	})

	it('shows a loading state, not the login page, while the probe is in flight', async () => {
		const probe = deferred()
		routeFetch({ [SESSION]: probe.handler, ...machinesRoutes })

		renderPanel('/machines')

		expect(screen.getByRole('status')).toHaveTextContent('Loading...')
		expect(screen.queryByRole('button', { name: 'Sign in' })).not.toBeInTheDocument()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/machines$/)

		await act(async () => {
			probe.answer(jsonResponse({ authenticated: true }))
		})
		expect(await screen.findByText('laptop')).toBeInTheDocument()
	})

	it('shows the login page when the probe answers 401, then signs in to the page asked for', async () => {
		routeFetch({
			[SESSION]: noSession,
			'POST /api/v1/login': () => jsonResponse({ csrfToken: 'csrf' }),
			...profilesRoutes,
		})

		renderPanel('/profiles')

		const submit = await findLoginForm()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/login$/)
		expect(screen.queryByText(sessionContent.unreachable)).not.toBeInTheDocument()

		fireEvent.change(screen.getByLabelText(/Username/), { target: { value: 'vini' } })
		fireEvent.change(screen.getByLabelText(/Password/), { target: { value: 'pw' } })
		fireEvent.change(screen.getByLabelText(/TOTP Code/), { target: { value: '123456' } })
		fireEvent.click(submit)

		expect(await screen.findByRole('link', { name: 'dev' })).toBeInTheDocument()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/profiles$/)
		expect(callsTo('POST /api/v1/login')).toEqual([{ username: 'vini', password: 'pw', totpCode: '123456' }])
		// An answer without a username (an older hub) shows none.
		expect(screen.queryByText(/signed in as/)).not.toBeInTheDocument()
	})

	it('shows the username the probe names in the header after a reload', async () => {
		routeFetch({ [SESSION]: () => jsonResponse({ authenticated: true, username: 'vini' }), ...machinesRoutes })

		renderPanel('/machines')

		expect(await screen.findByText('signed in as vini')).toBeInTheDocument()
	})

	it('adoptSession after a setup_required probe clears setupRequired and opens the machines without a probe', async () => {
		function Grab() {
			const auth = useAuth()
			return (
				<>
					<div data-testid="auth">{`${auth.status} setupRequired=${auth.setupRequired} user=${auth.username ?? '-'}`}</div>
					<button onClick={() => auth.adoptSession('vini')}>adopt</button>
					<Link to="/machines">go to machines</Link>
				</>
			)
		}
		routeFetch({
			[SESSION]: () => jsonResponse({ error: 'admin setup required', code: 'setup_required' }, 503),
			'GET /api/v1/setup': () => jsonResponse({ state: 'open', stage: 'code', loopback: true }),
			...machinesRoutes,
		})
		render(
			<MemoryRouter initialEntries={['/machines']}>
				<AuthProvider>
					<App />
					<Grab />
					<LocationProbe />
				</AuthProvider>
			</MemoryRouter>,
		)

		await screen.findByLabelText(/Setup code/)
		expect(screen.getByTestId('auth')).toHaveTextContent('unauthenticated setupRequired=true user=-')
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/setup$/)

		fireEvent.click(screen.getByRole('button', { name: 'adopt' }))
		expect(screen.getByTestId('auth')).toHaveTextContent('authenticated setupRequired=false user=vini')

		fireEvent.click(screen.getByRole('link', { name: 'go to machines' }))
		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/machines$/)
		expect(callsTo(SESSION)).toHaveLength(1)
	})

	it('rethrows the login failure unchanged, so the page can read its status', async () => {
		let caught: unknown
		function Probe() {
			const { login, status } = useAuth()
			if (status === 'unknown') {
				return null
			}
			return <button onClick={() => login({ username: 'u', password: 'p', totpCode: '000000' }).catch((e: unknown) => { caught = e })}>try</button>
		}
		routeFetch({ [SESSION]: noSession, 'POST /api/v1/login': () => jsonResponse({ error: 'too many failed login attempts' }, 429) })
		render(<MemoryRouter><AuthProvider><Probe /></AuthProvider></MemoryRouter>)

		fireEvent.click(await screen.findByRole('button', { name: 'try' }))

		await vi.waitFor(() => expect(caught).toBeInstanceOf(ApiError))
		expect((caught as ApiError).status).toBe(429)
		expect((caught as ApiError).message).toBe('too many failed login attempts')
	})

	it.each([
		['a network error', () => Promise.reject(new TypeError('Failed to fetch secret-detail'))],
		['a 500', () => jsonResponse({ error: 'internal error secret-detail' }, 500)],
		['a 502 without a JSON body', () => ({ ok: false, status: 502, statusText: 'Bad Gateway secret-detail', json: async () => { throw new SyntaxError('no json') } }) as unknown as Response],
	] as Array<[string, RouteHandler]>)('shows the login page with a fixed notice after %s on the probe', async (_what, handler) => {
		routeFetch({ [SESSION]: handler })

		renderPanel('/machines')

		await findLoginForm()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/login$/)
		expect(screen.getByText(sessionContent.unreachable)).toBeInTheDocument()
		expect(screen.getByLabelText(/Password/)).toBeInTheDocument()
		expectUniqueControlNames()
		expect(document.body).not.toHaveTextContent(/secret-detail|Failed to fetch|internal error|Bad Gateway/)
	})

	it('redirects the login page to the machine list when the session is valid', async () => {
		routeFetch({ [SESSION]: authenticated, ...machinesRoutes })

		renderPanel('/login')

		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/machines$/)
		expect(screen.queryByRole('button', { name: 'Sign in' })).not.toBeInTheDocument()
	})

	it('logs out through the hub and shows the login page', async () => {
		routeFetch({
			[SESSION]: authenticated,
			'POST /api/v1/logout': () => jsonResponse(undefined, 204),
			...machinesRoutes,
		})

		renderPanel('/machines')
		await screen.findByText('laptop')

		fireEvent.click(screen.getByRole('button', { name: 'Logout' }))

		await findLoginForm()
		expect(callsTo('POST /api/v1/logout')).toHaveLength(1)
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/login$/)
		expect(screen.queryByText('laptop')).not.toBeInTheDocument()
		// The panel does not probe again: the logout decided.
		expect(callsTo(SESSION)).toHaveLength(1)
	})

	it('still ends logged out when the logout call fails', async () => {
		routeFetch({
			[SESSION]: authenticated,
			'POST /api/v1/logout': () => Promise.reject(new TypeError('Failed to fetch')),
			...machinesRoutes,
		})

		renderPanel('/machines')
		await screen.findByText('laptop')

		fireEvent.click(screen.getByRole('button', { name: 'Logout' }))

		await findLoginForm()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/login$/)
	})

	it('sends the panel to the login page when a later call answers 401, where the probe finds no session', async () => {
		routeFetch({
			[SESSION]: authenticated,
			'GET /api/v1/machines': noSession,
			'GET /api/v1/tags': noSession,
		})
		const location = stubLocation()

		const first = renderPanel('/machines')

		// The session expired after the load probe: the machines call's 401
		// loads /login (api/http.ts, the one place for a lost session).
		await vi.waitFor(() => expect(location.href).toBe('/login'))
		first.unmount()
		vi.restoreAllMocks()

		// That load probes again and finds no session.
		routeFetch({ [SESSION]: noSession })
		renderPanel('/login')
		await findLoginForm()
		expect(screen.getByTestId('location')).toHaveTextContent(/^\/login$/)
	})
})
