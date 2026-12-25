import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { App } from '../App'
import { AuthProvider } from '../hooks/useAuth'
import { callsTo, deferred, inTurn, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

const SESSION = 'GET /api/v1/session'
const STATUS = 'GET /api/v1/setup'
const TOTP = 'GET /api/v1/setup/totp'
const START = 'POST /api/v1/setup/start'
const ACCOUNT = 'POST /api/v1/setup/account'
const VERIFY = 'POST /api/v1/setup/verify'
const CODES = 'POST /api/v1/setup/codes'
const FINISH = 'POST /api/v1/setup/finish'
const CANCEL = 'POST /api/v1/setup/cancel'

const SECRET = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
const URI = `otpauth://totp/envmgr:vini@hub-1?algorithm=SHA1&digits=6&issuer=envmgr&period=30&secret=${SECRET}`
const RECOVERY = Array.from({ length: 10 }, (_, i) => `abc${i}-defg-hjkm-np${i}q`)
const NEW_RECOVERY = Array.from({ length: 10 }, (_, i) => `zzz${i}-yyyy-xxxx-ww${i}v`)

function qrRows(size = 21): string[] {
	return Array.from({ length: size }, (_, y) => Array.from({ length: size }, (_, x) => ((x + y) % 3 === 0 ? '1' : '0')).join(''))
}

const totpView = { stage: 'verify', username: 'vini', totpSecret: SECRET, otpauthURI: URI, qr: { size: 21, rows: qrRows() } }

const setupRequired: RouteHandler = () => jsonResponse({ error: 'admin setup required', code: 'setup_required' }, 503)

function withRetryAfter(response: Response, seconds: string): Response {
	return { ...response, headers: new Headers({ 'Retry-After': seconds }) } as Response
}

function baseRoutes(): Record<string, RouteHandler> {
	return {
		[SESSION]: setupRequired,
		[STATUS]: () => jsonResponse({ state: 'open', stage: 'code', expiresAt: '2026-12-10T15:30:00Z', loopback: false }),
		[START]: () => jsonResponse({ stage: 'account', csrfToken: 'setup-csrf', sessionExpiresAt: '2026-12-10T16:00:00Z' }),
		[ACCOUNT]: () => jsonResponse(totpView),
		[TOTP]: () => jsonResponse(totpView),
		[VERIFY]: () => jsonResponse({ stage: 'codes', recoveryCodes: RECOVERY }),
		[CODES]: () => jsonResponse({ stage: 'codes', recoveryCodes: NEW_RECOVERY }),
		[FINISH]: () => jsonResponse({ username: 'vini', csrfToken: 'login-csrf' }),
		[CANCEL]: () => jsonResponse({ stage: 'code' }),
		'GET /api/v1/machines': () => jsonResponse({ machines: [{ name: 'laptop', role: 'rw', caps: [], enrolledAt: '2026-12-01T10:00:00Z', online: true }] }),
		'GET /api/v1/tags': () => jsonResponse({ tags: {} }),
		'GET /api/v1/config-servers': () => jsonResponse({ servers: [] }),
	}
}

function LocationProbe() {
	const location = useLocation()
	return (
		<>
			<div data-testid="location">{location.pathname + location.search + location.hash}</div>
			<div data-testid="location-state">{JSON.stringify(location.state ?? null)}</div>
		</>
	)
}

function renderPanel(path: string, routes: Record<string, RouteHandler> = baseRoutes()) {
	routeFetch(routes)
	return render(
		<MemoryRouter initialEntries={[path]}>
			<AuthProvider>
				<App />
				<LocationProbe />
			</AuthProvider>
		</MemoryRouter>,
	)
}

function type(label: string, value: string) {
	fireEvent.change(screen.getByLabelText(label, { exact: false }), { target: { value } })
}

function field(label: RegExp): HTMLElement {
	return screen.getByLabelText(label)
}

async function codeStage() {
	return screen.findByRole('button', { name: 'Continue' })
}

async function toAccount() {
	await codeStage()
	fireEvent.change(field(/^Setup code/), { target: { value: 'abcd-efgh-ijkl-mnop-qrst-uvwx' } })
	fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
	await screen.findByLabelText(/^Confirm password/)
}

async function toVerify() {
	await toAccount()
	fireEvent.change(field(/^Username/), { target: { value: 'vini' } })
	fireEvent.change(field(/^Password/), { target: { value: 'a long password' } })
	fireEvent.change(field(/^Confirm password/), { target: { value: 'a long password' } })
	fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
	await screen.findByRole('img', { name: 'QR code for your authenticator app' })
}

async function toCodes() {
	await toVerify()
	fireEvent.change(field(/^6-digit code/), { target: { value: '123456' } })
	fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
	await screen.findByRole('list', { name: 'Recovery codes' })
}

function location(): string {
	return screen.getByTestId('location').textContent ?? ''
}

describe('first-run setup page', () => {
	beforeEach(() => {
		vi.spyOn(Storage.prototype, 'setItem')
	})

	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	it('sends every route to /setup while the hub has no admin', async () => {
		renderPanel('/machines')

		await codeStage()
		expect(location()).toBe('/setup')
		expect(screen.getByRole('heading', { name: 'envmgr.admin' })).toBeInTheDocument()
		expect(screen.getByRole('heading', { name: 'Create the admin account' })).toBeInTheDocument()
		expect(callsTo('GET /api/v1/machines')).toHaveLength(0)
	})

	it('shows the session loading state until the probe answers', async () => {
		const probe = deferred()
		renderPanel('/setup', { ...baseRoutes(), [SESSION]: probe.handler })

		expect(screen.getByRole('status')).toHaveTextContent('Loading...')
		expect(callsTo(STATUS)).toHaveLength(0)

		await act(async () => {
			probe.answer(jsonResponse({ error: 'admin setup required', code: 'setup_required' }, 503))
		})
		await codeStage()
	})

	it('shows the code stage with its field, intro and the exposure note on a non-loopback hub', async () => {
		renderPanel('/setup')

		await codeStage()
		expect(screen.getByText(/Enter the setup code that envmgr parent serve printed/)).toBeInTheDocument()
		expect(screen.getByText(/This hub is reachable from the network/)).toBeInTheDocument()
		const code = field(/^Setup code/)
		expect(code).toHaveAttribute('autocomplete', 'off')
		expect(code).toHaveAttribute('spellcheck', 'false')
		expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
		expect(screen.queryByRole('button', { name: 'Start over' })).not.toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('leaves out the exposure note on a loopback hub', async () => {
		renderPanel('/setup', { ...baseRoutes(), [STATUS]: () => jsonResponse({ state: 'open', stage: 'code', loopback: true }) })

		await codeStage()
		expect(screen.queryByText(/This hub is reachable from the network/)).not.toBeInTheDocument()
	})

	it('runs the whole setup, lands signed in on /machines and keeps the secrets out of storage and the URL', async () => {
		renderPanel('/setup')

		await toAccount()
		expect(callsTo(START)).toEqual([{ code: 'abcd-efgh-ijkl-mnop-qrst-uvwx' }])
		const username = field(/^Username/)
		expect(username).toHaveAttribute('autocomplete', 'username')
		expect(username).toHaveAttribute('autocapitalize', 'none')
		expect(screen.getByText(/username must be 1-32 characters/)).toBeInTheDocument()
		expect(field(/^Password/)).toHaveAttribute('autocomplete', 'new-password')
		expect(field(/^Confirm password/)).toHaveAttribute('autocomplete', 'new-password')
		expect(screen.getByRole('button', { name: 'Start over' })).toBeInTheDocument()

		fireEvent.change(field(/^Username/), { target: { value: 'vini' } })
		fireEvent.change(field(/^Password/), { target: { value: 'a long password' } })
		fireEvent.change(field(/^Confirm password/), { target: { value: 'a long passwork' } })
		expect(screen.getByText('The passwords do not match.')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
		fireEvent.change(field(/^Confirm password/), { target: { value: 'a long password' } })
		expect(screen.queryByText('The passwords do not match.')).not.toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

		await screen.findByRole('img', { name: 'QR code for your authenticator app' })
		expect(callsTo(ACCOUNT)).toEqual([{ username: 'vini', password: 'a long password' }])
		expect(screen.getByTestId('totp-secret')).toHaveTextContent('JBSW Y3DP EHPK 3PXP JBSW Y3DP EHPK 3PXP')
		expect(screen.getByRole('link', { name: 'Open in authenticator app' })).toHaveAttribute('href', URI)
		expect(screen.getByRole('button', { name: 'Copy' })).toBeInTheDocument()
		expect(screen.getByText(/delete that entry: only this one will work/)).toBeInTheDocument()
		const totp = field(/^6-digit code/)
		expect(totp).toHaveAttribute('autocomplete', 'one-time-code')
		expect(totp).toHaveAttribute('inputmode', 'numeric')
		expectUniqueControlNames()

		fireEvent.change(totp, { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: 'Verify' }))

		const list = await screen.findByRole('list', { name: 'Recovery codes' })
		expect(callsTo(VERIFY)).toEqual([{ totpCode: '123456' }])
		expect(within(list).getAllByRole('listitem').map((li) => li.textContent)).toEqual(RECOVERY)
		expect(screen.queryByTestId('totp-secret')).not.toBeInTheDocument()
		expect(screen.getByText(/They are shown only now/)).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Copy all' })).toBeInTheDocument()
		const finish = screen.getByRole('button', { name: 'Finish' })
		expect(finish).toBeDisabled()
		fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))
		expect(finish).toBeEnabled()

		// Neither the URL nor the history state ever held a secret.
		const seen = location() + screen.getByTestId('location-state').textContent
		expect(seen).not.toContain(SECRET)
		expect(seen).not.toContain(RECOVERY[0])

		fireEvent.click(finish)

		expect(await screen.findByText('Your admin is ready')).toBeInTheDocument()
		expect(callsTo(FINISH)).toEqual([{ savedRecoveryCodes: true }])
		// The optional last step, in the new session; it can be skipped.
		expect(location()).toBe('/config-servers')
		fireEvent.click(screen.getByRole('link', { name: 'Skip for now' }))
		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(location()).toBe('/machines')
		expect(screen.getByText('signed in as vini')).toBeInTheDocument()
		// adoptSession: no second probe.
		expect(callsTo(SESSION)).toHaveLength(1)
		expect(Storage.prototype.setItem).not.toHaveBeenCalled()
		expect(window.localStorage.length).toBe(0)
		expect(window.sessionStorage.length).toBe(0)
	})

	it('keeps Finish disabled while its request runs, so a double click sends one finish', async () => {
		const answer = deferred()
		renderPanel('/setup', { ...baseRoutes(), [FINISH]: answer.handler })
		await toCodes()
		fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))

		const finish = screen.getByRole('button', { name: 'Finish' })
		fireEvent.click(finish)
		expect(finish).toBeDisabled()
		fireEvent.click(finish)
		expect(callsTo(FINISH)).toHaveLength(1)

		await act(async () => {
			answer.answer(jsonResponse({ username: 'vini', csrfToken: 'c' }))
		})
		expect(await screen.findByText('Your admin is ready')).toBeInTheDocument()
	})

	it('sends a finish that asks for a sign-in to /login with its notice', async () => {
		renderPanel('/setup', { ...baseRoutes(), [FINISH]: () => jsonResponse({ username: 'vini', signInRequired: true }) })
		await toCodes()
		fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))
		fireEvent.click(screen.getByRole('button', { name: 'Finish' }))

		expect(await screen.findByText('The admin was created. Sign in.')).toBeInTheDocument()
		expect(location()).toBe('/login')
		expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
	})

	it('shows a new set of codes and asks for the confirmation again', async () => {
		renderPanel('/setup')
		await toCodes()
		fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))

		fireEvent.click(screen.getByRole('button', { name: 'Show new codes' }))

		const list = await screen.findByText(NEW_RECOVERY[0])
		expect(list).toBeInTheDocument()
		expect(screen.queryByText(RECOVERY[0])).not.toBeInTheDocument()
		expect(screen.getByRole('checkbox', { name: 'I saved these recovery codes' })).not.toBeChecked()
		expect(screen.getByRole('button', { name: 'Finish' })).toBeDisabled()
		expect(callsTo(CODES)).toEqual([{}])
	})

	// Gate review finding 4: a stage change never leaves the focus on <body>.
	it('moves the focus to the card heading or the first field on every stage change', async () => {
		renderPanel('/setup')
		await codeStage()
		expect(field(/^Setup code/)).toHaveFocus()

		await toAccount()
		expect(field(/^Username/)).toHaveFocus()

		fireEvent.change(field(/^Username/), { target: { value: 'vini' } })
		fireEvent.change(field(/^Password/), { target: { value: 'a long password' } })
		fireEvent.change(field(/^Confirm password/), { target: { value: 'a long password' } })
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
		await screen.findByRole('img', { name: 'QR code for your authenticator app' })
		const heading = screen.getByRole('heading', { name: 'Create the admin account' })
		expect(heading).toHaveFocus()
		expect(heading).toHaveAttribute('tabindex', '-1')

		fireEvent.change(field(/^6-digit code/), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
		await screen.findByRole('list', { name: 'Recovery codes' })
		expect(screen.getByRole('heading', { name: 'Create the admin account' })).toHaveFocus()

		fireEvent.click(screen.getByRole('button', { name: 'Start over' }))
		await codeStage()
		expect(field(/^Setup code/)).toHaveFocus()
	})

	it('moves the focus to the card heading when a reload lands on a notice', async () => {
		renderPanel('/setup', { ...baseRoutes(), [STATUS]: () => jsonResponse({ state: 'expired', loopback: true }) })
		await screen.findByText(/The setup code expired/)
		expect(screen.getByRole('heading', { name: 'Create the admin account' })).toHaveFocus()
	})

	it('goes back from verify to the account step', async () => {
		renderPanel('/setup')
		await toVerify()

		fireEvent.click(screen.getByRole('button', { name: 'Back' }))

		expect(await screen.findByLabelText(/^Confirm password/)).toBeInTheDocument()
		expect(screen.queryByTestId('totp-secret')).not.toBeInTheDocument()
	})

	it('starts over from a later stage through the cancel route', async () => {
		renderPanel('/setup')
		await toAccount()

		fireEvent.click(screen.getByRole('button', { name: 'Start over' }))

		await codeStage()
		expect(callsTo(CANCEL)).toEqual([{}])
		expect(screen.getByLabelText(/^Setup code/)).toHaveValue('')
	})

	it('picks up a reloaded verify stage from the hub', async () => {
		renderPanel('/setup', { ...baseRoutes(), [STATUS]: () => jsonResponse({ state: 'open', stage: 'verify', username: 'vini', loopback: true }) })

		expect(await screen.findByRole('img', { name: 'QR code for your authenticator app' })).toBeInTheDocument()
		expect(callsTo(TOTP)).toHaveLength(1)
	})

	it('offers a new set on a reloaded codes stage, where the hub sends none again', async () => {
		renderPanel('/setup', { ...baseRoutes(), [STATUS]: () => jsonResponse({ state: 'open', stage: 'codes', username: 'vini', loopback: true }) })

		expect(await screen.findByText(/this page was reloaded/)).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Finish' })).toBeDisabled()
		fireEvent.click(screen.getByRole('button', { name: 'Show new codes' }))
		expect(await screen.findByText(NEW_RECOVERY[0])).toBeInTheDocument()
	})

	it.each([
		['expired', 'The setup code expired. Restart envmgr parent serve to get a new one, or create the admin with envmgr parent admin init.'],
		['disabled', 'The setup code was disabled after too many wrong attempts. Restart envmgr parent serve to get a new one, or create the admin with envmgr parent admin init.'],
		['off', 'The setup page is turned off on this hub. Create the admin with envmgr parent admin init.'],
	])('shows the %s page from the hub state', async (state, text) => {
		renderPanel('/setup', { ...baseRoutes(), [STATUS]: () => jsonResponse({ state }) })

		expect(await screen.findByText(text)).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Continue' })).not.toBeInTheDocument()
	})

	it('sends /setup to /login when the hub answers 404 before any stage', async () => {
		renderPanel('/setup', { ...baseRoutes(), [SESSION]: () => jsonResponse({ error: 'unauthenticated' }, 401), [STATUS]: () => jsonResponse({ error: 'not found' }, 404) })

		expect(await screen.findByRole('button', { name: 'Sign in' })).toBeInTheDocument()
		expect(location()).toBe('/login')
	})

	it('keeps a signed-in panel signed in when /setup is opened by hand', async () => {
		renderPanel('/setup', { ...baseRoutes(), [SESSION]: () => jsonResponse({ authenticated: true, username: 'vini' }), [STATUS]: () => jsonResponse({ error: 'not found' }, 404) })

		expect(await screen.findByText('laptop')).toBeInTheDocument()
		expect(location()).toBe('/machines')
	})

	it('shows the server text for a wrong setup code and stays on the code stage', async () => {
		renderPanel('/setup', { ...baseRoutes(), [START]: () => jsonResponse({ error: 'invalid setup code' }, 401) })
		await codeStage()

		type('Setup code', 'wrong')
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

		expect(await screen.findByText('invalid setup code')).toBeInTheDocument()
		expect(location()).toBe('/setup')
	})

	it.each([
		['840', '14 minutes'],
		['30', '1 minute'],
	])('names the wait in minutes for a locked setup code (Retry-After %s)', async (seconds, wait) => {
		renderPanel('/setup', { ...baseRoutes(), [START]: () => withRetryAfter(jsonResponse({ error: 'too many wrong setup codes; try again later' }, 429), seconds) })
		await codeStage()

		type('Setup code', 'wrong')
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

		expect(await screen.findByText(`Too many wrong setup codes. Try again in ${wait}, or create the admin with envmgr parent admin init.`)).toBeInTheDocument()
	})

	it('shows the disabled page when start answers 410 setup_disabled', async () => {
		renderPanel('/setup', { ...baseRoutes(), [START]: () => jsonResponse({ error: 'the setup code is disabled', code: 'setup_disabled' }, 410) })
		await codeStage()

		type('Setup code', 'x')
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

		expect(await screen.findByText(/The setup code was disabled after too many wrong attempts/)).toBeInTheDocument()
	})

	it.each([
		['400 username rule', 400, { error: "username must be 1-32 characters: a lower-case letter, then lower-case letters, digits, '.', '_' or '-'" }],
		['400 password rule', 400, { error: 'password must be at least 12 characters' }],
		['429 busy slot', 429, { error: 'another setup step is running; try again shortly' }],
	])('shows the server text of an account %s', async (_what, status, body) => {
		renderPanel('/setup', { ...baseRoutes(), [ACCOUNT]: () => jsonResponse(body, status) })
		await toAccount()
		fireEvent.change(field(/^Username/), { target: { value: 'Vini' } })
		fireEvent.change(field(/^Password/), { target: { value: 'short' } })
		fireEvent.change(field(/^Confirm password/), { target: { value: 'short' } })
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

		expect(await screen.findByRole('alert')).toHaveTextContent(body.error)
		expect(screen.getByLabelText(/^Confirm password/)).toBeInTheDocument()
	})

	it('goes back to the code stage when the setup session ended', async () => {
		renderPanel('/setup', { ...baseRoutes(), [ACCOUNT]: () => jsonResponse({ error: 'this setup session ended; enter the setup code again', code: 'setup_session' }, 401) })
		await toAccount()
		fireEvent.change(field(/^Username/), { target: { value: 'vini' } })
		fireEvent.change(field(/^Password/), { target: { value: 'a long password' } })
		fireEvent.change(field(/^Confirm password/), { target: { value: 'a long password' } })
		fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

		expect(await screen.findByText('This setup session ended. Enter the setup code again.')).toBeInTheDocument()
		expect(screen.getByLabelText(/^Setup code/)).toBeInTheDocument()
		expect(location()).toBe('/setup')
	})

	it('says the TOTP code is wrong and stays on verify', async () => {
		renderPanel('/setup', { ...baseRoutes(), [VERIFY]: inTurn(() => jsonResponse({ error: 'invalid TOTP code' }, 401), () => jsonResponse({ stage: 'codes', recoveryCodes: RECOVERY })) })
		await toVerify()
		fireEvent.change(field(/^6-digit code/), { target: { value: '000000' } })
		fireEvent.click(screen.getByRole('button', { name: 'Verify' }))

		expect(await screen.findByText(/That code is not right/)).toBeInTheDocument()
		expect(screen.getByRole('img', { name: 'QR code for your authenticator app' })).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
		expect(await screen.findByRole('list', { name: 'Recovery codes' })).toBeInTheDocument()
	})

	it.each([
		['a 404 met during a stage', ACCOUNT, () => jsonResponse({ error: 'not found' }, 404)],
		['a finish that lost the race', FINISH, () => jsonResponse({ error: 'an admin already exists; sign in instead', code: 'admin_exists' }, 409)],
	] as Array<[string, string, RouteHandler]>)('tells the owner to stop the hub after %s, with a Sign in that reaches the login page', async (_what, route, handler) => {
		renderPanel('/setup', { ...baseRoutes(), [route]: handler })
		if (route === FINISH) {
			await toCodes()
			fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))
			fireEvent.click(screen.getByRole('button', { name: 'Finish' }))
		} else {
			await toAccount()
			fireEvent.change(field(/^Username/), { target: { value: 'vini' } })
			fireEvent.change(field(/^Password/), { target: { value: 'a long password' } })
			fireEvent.change(field(/^Confirm password/), { target: { value: 'a long password' } })
			fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
		}

		expect(await screen.findByText('An admin already exists. If you did not just create it, someone else finished the setup first: stop the hub now.')).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))

		expect(await screen.findByLabelText(/^Username/)).toBeInTheDocument()
		expect(location()).toBe('/login')
	})

	it('shows the busy text with Try again, which sends the finish again', async () => {
		renderPanel('/setup', {
			...baseRoutes(),
			[FINISH]: inTurn(() => jsonResponse({ error: 'the admin credentials are being written by another envmgr; try again', code: 'setup_busy' }, 503), () => jsonResponse({ username: 'vini', csrfToken: 'c' })),
		})
		await toCodes()
		fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))
		fireEvent.click(screen.getByRole('button', { name: 'Finish' }))

		expect(await screen.findByText(/being written by another envmgr/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Try again' }))

		expect(await screen.findByText('Your admin is ready')).toBeInTheDocument()
		expect(callsTo(FINISH)).toHaveLength(2)
	})

	it('shows the generic text for any other failure', async () => {
		renderPanel('/setup', { ...baseRoutes(), [FINISH]: () => jsonResponse({ error: 'internal error' }, 500) })
		await toCodes()
		fireEvent.click(screen.getByRole('checkbox', { name: 'I saved these recovery codes' }))
		fireEvent.click(screen.getByRole('button', { name: 'Finish' }))

		expect(await screen.findByText("Setup failed. Check the hub's log.")).toBeInTheDocument()
		expect(screen.queryByText('internal error')).not.toBeInTheDocument()
	})

	it('sends a signed-in panel to /setup when a later call answers 503 setup_required', async () => {
		renderPanel('/machines', {
			...baseRoutes(),
			[SESSION]: () => jsonResponse({ authenticated: true, username: 'vini' }),
			'GET /api/v1/machines': setupRequired,
			'GET /api/v1/tags': setupRequired,
		})

		await codeStage()
		expect(location()).toBe('/setup')
		expect(screen.queryByText('signed in as vini')).not.toBeInTheDocument()
	})
})
