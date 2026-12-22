import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { MachineDetail } from './MachineDetail'
import { SUMMARY_RELOAD_FIRST_MS, SUMMARY_RELOADS } from '../components/dotfiles/DotfilesTab'
import { callsTo, inTurn, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

// GET /api/v1/machines/{name} exactly as the hub writes it: `caps` is always
// an array, `[]` for a machine holding no grant; `inventory` is left out
// until the machine uploads one (omitempty); inside an inventory a Go nil
// slice arrives as null and the distro fields are left out off Linux.

// A machine with no grant and no inventory (invited with --no-inventory, or
// after its last grant was removed from the panel).
const bareMachine = {
	name: 'laptop',
	role: 'rw',
	caps: [],
	enrolledAt: '2026-12-01T10:00:00Z',
	lastSeen: '2026-12-08T09:00:00Z',
	online: true,
}

// A Windows machine: no distro, no profiles yet, nothing configured.
const windowsMachine = {
	name: 'winbox',
	role: 'rw',
	caps: ['inventory', 'hosts'],
	enrolledAt: '2026-12-01T10:00:00Z',
	lastSeen: '2026-12-08T09:00:00Z',
	online: true,
	inventory: {
		system: { os: 'windows', arch: 'amd64', hostname: 'WINBOX', envmgrVersion: '1.0.0-beta.5', shells: null },
		profiles: null,
		hash: '9f2c4e',
		collectedAt: '2026-12-08T08:59:00Z',
	},
}

// A Linux machine with a distro, a profile whose varNames is null, and the
// hosts part of the inventory.
const linuxMachine = {
	name: 'devbox',
	role: 'rw',
	caps: ['inventory', 'hosts'],
	enrolledAt: '2026-12-01T10:00:00Z',
	online: false,
	inventory: {
		system: {
			os: 'linux',
			arch: 'arm64',
			distroId: 'ubuntu',
			distroVersion: '24.04',
			wsl: true,
			hostname: 'devbox',
			envmgrVersion: '1.0.0-beta.5',
			shells: [{ kind: 'bash', path: '/home/dev/.bashrc', hookInstalled: true }],
			selectedProfile: 'dev',
		},
		profiles: [
			{ name: 'dev', varNames: ['API_URL', 'API_KEY'], hostsEntryCount: 2, remoteWritten: true, hasReferences: false },
			{ name: 'empty', varNames: null, hostsEntryCount: 0, remoteWritten: false, hasReferences: false },
		],
		hosts: { hasManagedBlock: true, groupCount: 1, appliedProfile: 'dev' },
		dotfiles: { registered: true, linksOk: 4, linksBroken: 0 },
		packages: { packageFileExists: false },
		hash: '1a2b3c',
		collectedAt: '2026-12-07T08:00:00Z',
	},
}

// LocationProbe shows where the router went.
function LocationProbe() {
	const location = useLocation()
	return <div data-testid="location">{location.pathname + location.search}</div>
}

function renderDetail(name: string) {
	return render(
		<MemoryRouter initialEntries={[`/machines/${name}`]}>
			<Routes>
				<Route path="/machines/:name" element={<MachineDetail />} />
			</Routes>
		</MemoryRouter>,
	)
}

describe('MachineDetail', () => {
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})

	it('shows every tab for a machine with no grant and no inventory', async () => {
		routeFetch({ 'GET /api/v1/machines/laptop': () => jsonResponse(bareMachine) })

		renderDetail('laptop')

		expect(await screen.findByRole('heading', { name: 'laptop' })).toBeInTheDocument()
		const tabs = screen.getAllByRole('tab').map((tab) => tab.textContent)
		expect(tabs).toEqual(['System', 'Profiles', 'Hosts', 'Dotfiles', 'Packages', 'Grants'])
		expect(screen.getByText(/No inventory collected yet/)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		expect(screen.getByText(/No inventory collected yet/)).toBeInTheDocument()
		expect(screen.getByText(/Hosts editing is not granted/)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))
		expect(screen.getByText('No removable grants on this machine')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('gives the real steps to grant hosts editing, keeping the machine\'s role and other grants', async () => {
		routeFetch({
			'GET /api/v1/machines/laptop': inTurn(
				() => jsonResponse(bareMachine),
				() => jsonResponse({ ...bareMachine, role: 'ro', caps: ['inventory'] }),
			),
		})

		const { unmount } = renderDetail('laptop')
		expect(await screen.findByRole('heading', { name: 'laptop' })).toBeInTheDocument()
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		const hint = screen.getByText(/Hosts editing is not granted/)
		expect(hint).toHaveTextContent('`envmgr parent revoke laptop`')
		// No inventory grant now: the new invite keeps it off.
		expect(hint).toHaveTextContent('`envmgr parent invite --name laptop --allow-hosts --no-inventory`;')
		expect(hint).toHaveTextContent('`envmgr join <code> --force`')
		expect(hint).toHaveTextContent("The revoke also drops the machine's tags.")
		expect(hint).not.toHaveTextContent(/read-only/)
		unmount()

		// A read-only machine keeps its role, and refuses hosts edits anyway.
		renderDetail('laptop')
		expect(await screen.findByRole('heading', { name: 'laptop' })).toBeInTheDocument()
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		const readOnlyHint = screen.getByText(/Hosts editing is not granted/)
		expect(readOnlyHint).toHaveTextContent('`envmgr parent invite --name laptop --read-only --allow-hosts`;')
		expect(readOnlyHint).toHaveTextContent('A read-only machine refuses hosts edits even then: leave out --read-only to allow them.')
	})

	it('copes with an older hub that leaves caps out for a machine without grants', async () => {
		const fromOlderHub: Record<string, unknown> = { ...bareMachine }
		delete fromOlderHub.caps
		routeFetch({ 'GET /api/v1/machines/laptop': () => jsonResponse(fromOlderHub) })

		renderDetail('laptop')

		expect(await screen.findByRole('heading', { name: 'laptop' })).toBeInTheDocument()
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		expect(screen.getByText(/Hosts editing is not granted/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))
		expect(screen.getByText('No removable grants on this machine')).toBeInTheDocument()
	})

	it('leaves the distro out on Windows and copes with a null profile list', async () => {
		routeFetch({ 'GET /api/v1/machines/winbox': () => jsonResponse(windowsMachine) })

		renderDetail('winbox')

		expect(await screen.findByText('windows')).toBeInTheDocument()
		expect(screen.getByText('WINBOX')).toBeInTheDocument()
		expect(screen.queryByText('Distro')).not.toBeInTheDocument()
		expect(screen.queryByText(/undefined/)).not.toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Profiles' }))
		expect(screen.getByText('No profiles on this machine')).toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		expect(screen.getByText('Not configured')).toBeInTheDocument()
		// The hosts forms follow the grant, not the inventory.
		expect(screen.getByRole('button', { name: 'Add entry' })).toBeInTheDocument()
	})

	it('shows the distro, the profiles (null variable lists as none) and the hosts summary', async () => {
		routeFetch({ 'GET /api/v1/machines/devbox': () => jsonResponse(linuxMachine) })

		renderDetail('devbox')

		expect(await screen.findByText('ubuntu 24.04')).toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Profiles' }))
		const devRow = screen.getByRole('row', { name: /^dev / })
		expect(within(devRow).getByText('2', { selector: 'td:nth-child(2)' })).toBeInTheDocument()
		const emptyRow = screen.getByRole('row', { name: /^empty / })
		expect(within(emptyRow).getByText('0', { selector: 'td:nth-child(2)' })).toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		expect(screen.getByText('Applied: dev')).toBeInTheDocument()
		expect(screen.getByText('1 group; this machine does not report the entries')).toBeInTheDocument()

		fireEvent.click(screen.getByRole('tab', { name: 'Dotfiles' }))
		expect(screen.getByText('4')).toBeInTheDocument()
		// No dotfiles grant, and an envmgr older than MIN_DOTFILES_VERSION.
		expect(screen.getByText(/Update envmgr on this machine: it reports envmgr 1\.0\.0-beta\.5/)).toBeInTheDocument()
		expect(screen.queryByText('envmgr agent allow dotfiles')).not.toBeInTheDocument()
	})

	it('shows the Dotfiles tab without an inventory: the allow hint follows the grant', async () => {
		routeFetch({ 'GET /api/v1/machines/laptop': () => jsonResponse(bareMachine) })

		renderDetail('laptop')
		await screen.findByRole('heading', { name: 'laptop' })
		fireEvent.click(screen.getByRole('tab', { name: 'Dotfiles' }))

		expect(screen.getByText(/No inventory collected yet: the summary appears/)).toBeInTheDocument()
		expect(screen.getByText('envmgr agent allow dotfiles')).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Check status' })).not.toBeInTheDocument()
	})

	it('reloads the machine when a dotfiles answer says the grant is gone', async () => {
		const granted = { ...linuxMachine, online: true, caps: ['inventory', 'dotfiles'], inventory: { ...linuxMachine.inventory, system: { ...linuxMachine.inventory.system, envmgrVersion: '1.0.0-beta.10' } } }
		let revoked = false
		routeFetch({
			'GET /api/v1/machines/devbox': () => jsonResponse(revoked ? { ...granted, caps: ['inventory'] } : granted),
			'POST /api/v1/machines/devbox/dotfiles/status': () => {
				revoked = true
				return jsonResponse({ error: 'dotfiles control was not granted', code: 'not_granted' }, 403)
			},
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Dotfiles' }))
		fireEvent.click(screen.getByRole('button', { name: 'Check status' }))

		await waitFor(() => {
			expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(2)
		})
		await waitFor(() => {
			expect(screen.queryByRole('button', { name: 'Check status' })).not.toBeInTheDocument()
		})
		expect(screen.getByText('envmgr agent allow dotfiles')).toBeInTheDocument()
	})

	it('reloads the machine after a dotfiles pull until its fresh inventory replaces the summary', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		const granted = { ...linuxMachine, online: true, caps: ['inventory', 'dotfiles'], inventory: { ...linuxMachine.inventory, system: { ...linuxMachine.inventory.system, envmgrVersion: '1.0.0-beta.10' } } }
		const fresh = { ...granted, inventory: { ...granted.inventory, dotfiles: { registered: true, linksOk: 6, linksBroken: 0 }, collectedAt: '2026-12-07T08:05:00Z' } }
		let gets = 0
		routeFetch({
			// The page's load and the reload right after the pull get the
			// inventory from before it; the machine's next upload comes later.
			'GET /api/v1/machines/devbox': () => {
				gets += 1
				return jsonResponse(gets <= 2 ? granted : fresh)
			},
			'POST /api/v1/machines/devbox/dotfiles/pull': () => jsonResponse({
				machine: 'devbox',
				repo: { git: true, branch: 'main', head: '9b1c0d2e3f4a', upstream: 'origin/main', ahead: 0, behind: 0, dirty: 0 },
				pulled: { from: '3f2a9c1d0e4b', to: '9b1c0d2e3f4a' },
				changed: true,
			}),
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Dotfiles' }))
		fireEvent.click(screen.getByRole('button', { name: 'Pull' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))
		await screen.findByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')
		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(2))
		// Let the effects run, as a browser does right after it paints.
		await act(async () => {})
		expect(screen.getByText(/Something changed on the machine since this summary/)).toBeInTheDocument()

		act(() => {
			vi.advanceTimersByTime(SUMMARY_RELOAD_FIRST_MS)
		})

		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(3))
		await waitFor(() => expect(screen.queryByText(/Something changed on the machine since this summary/)).not.toBeInTheDocument())
		await act(async () => {})
		expect(screen.getByText('6')).toBeInTheDocument()
		act(() => {
			vi.advanceTimersByTime(SUMMARY_RELOAD_FIRST_MS * 2 ** SUMMARY_RELOADS)
		})
		expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(3)
	})

	it('keeps the tab, the pull outcome and the summary when a follow-up reload fails, and recovers on the next one', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		const granted = { ...linuxMachine, online: true, caps: ['inventory', 'dotfiles'], inventory: { ...linuxMachine.inventory, system: { ...linuxMachine.inventory.system, envmgrVersion: '1.0.0-beta.10' } } }
		const fresh = { ...granted, inventory: { ...granted.inventory, dotfiles: { registered: true, linksOk: 6, linksBroken: 0 }, collectedAt: '2026-12-07T08:05:00Z' } }
		let gets = 0
		routeFetch({
			// The page's load and the reload right after the pull; the first
			// follow-up fails (a hub or network blip); the next one brings the
			// machine's fresh inventory.
			'GET /api/v1/machines/devbox': () => {
				gets += 1
				if (gets === 3) {
					return jsonResponse({ error: 'internal error' }, 500)
				}
				return jsonResponse(gets <= 2 ? granted : fresh)
			},
			'POST /api/v1/machines/devbox/dotfiles/pull': () => jsonResponse({
				machine: 'devbox',
				repo: { git: true, branch: 'main', head: '9b1c0d2e3f4a', upstream: 'origin/main', ahead: 0, behind: 0, dirty: 0 },
				pulled: { from: '3f2a9c1d0e4b', to: '9b1c0d2e3f4a' },
				changed: true,
			}),
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Dotfiles' }))
		fireEvent.click(screen.getByRole('button', { name: 'Pull' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))
		await screen.findByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')
		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(2))
		await act(async () => {})

		act(() => {
			vi.advanceTimersByTime(SUMMARY_RELOAD_FIRST_MS)
		})
		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(3))
		await waitFor(() => expect(screen.getByText(/could not be read again \(internal error\)/)).toBeInTheDocument())

		// The failed reload replaced nothing: the open dialog with its outcome,
		// the tab and the summary with its notice are all still there.
		expect(within(screen.getByRole('dialog')).getByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')).toBeInTheDocument()
		expect(screen.getByRole('heading', { name: 'devbox', hidden: true })).toBeInTheDocument()
		expect(screen.getByText('Links OK').nextElementSibling?.textContent).toBe('4')
		expect(screen.getByText(/Something changed on the machine since this summary/)).toBeInTheDocument()

		// The next scheduled reload reads the machine again: the notice goes.
		act(() => {
			vi.advanceTimersByTime(SUMMARY_RELOAD_FIRST_MS * 2)
		})
		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(4))
		await waitFor(() => expect(screen.queryByText(/could not be read again/)).not.toBeInTheDocument())
		expect(screen.getByText('Links OK').nextElementSibling?.textContent).toBe('6')
		expect(screen.queryByText(/Something changed on the machine since this summary/)).not.toBeInTheDocument()
		expect(within(screen.getByRole('dialog')).getByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')).toBeInTheDocument()
	})

	it('keeps an open plan dialog and its typed code when a follow-up reload fails', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		const granted = { ...linuxMachine, online: true, caps: ['inventory', 'dotfiles'], inventory: { ...linuxMachine.inventory, system: { ...linuxMachine.inventory.system, envmgrVersion: '1.0.0-beta.10' } } }
		let gets = 0
		routeFetch({
			'GET /api/v1/machines/devbox': () => {
				gets += 1
				return gets === 3 ? jsonResponse({ error: 'internal error' }, 500) : jsonResponse(granted)
			},
			'POST /api/v1/machines/devbox/dotfiles/pull': () => jsonResponse({
				machine: 'devbox',
				repo: { git: true, branch: 'main', head: '9b1c0d2e3f4a', upstream: 'origin/main', ahead: 0, behind: 0, dirty: 0 },
				pulled: { from: '3f2a9c1d0e4b', to: '9b1c0d2e3f4a' },
				changed: true,
			}),
			'POST /api/v1/machines/devbox/dotfiles/plan': () => jsonResponse({
				machine: 'devbox',
				mode: 'link',
				planId: '3f2a9c1d0e4b5a697887766554433221ffeeddccbbaa99887766554433221100',
				repo: { git: true, branch: 'main', head: '9b1c0d2e3f4a', upstream: 'origin/main', ahead: 0, behind: 0, dirty: 0 },
				entries: [{ src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', state: 'missing', op: 'would-linked' }],
				counts: { change: 1, ok: 0, skipped: 0, refused: 0 },
			}),
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Dotfiles' }))
		fireEvent.click(screen.getByRole('button', { name: 'Pull' }))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))
		await screen.findByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')
		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(2))
		await act(async () => {})
		// The admin goes on to the plan, as the pull dialog offers.
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Show plan' }))
		const dialog = await screen.findByRole('dialog', { name: /Plan and link dotfiles on devbox/ })
		await within(dialog).findByTestId('dotfiles-plan-id')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123' } })

		act(() => {
			vi.advanceTimersByTime(SUMMARY_RELOAD_FIRST_MS)
		})
		await waitFor(() => expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(3))
		await waitFor(() => expect(screen.getByText(/could not be read again \(internal error\)/)).toBeInTheDocument())

		const still = screen.getByRole('dialog', { name: /Plan and link dotfiles on devbox/ })
		expect(within(still).getByLabelText('TOTP Code')).toHaveValue('123')
	})

	it('shows the error page when the first read of the machine fails', async () => {
		routeFetch({ 'GET /api/v1/machines/devbox': () => jsonResponse({ error: 'internal error' }, 500) })

		renderDetail('devbox')

		expect(await screen.findByText('internal error')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
		expect(screen.queryByRole('tab')).not.toBeInTheDocument()
	})

	it('lists dotfiles among the removable grants', async () => {
		routeFetch({ 'GET /api/v1/machines/winbox': () => jsonResponse({ ...windowsMachine, caps: ['inventory', 'hosts', 'dotfiles'] }) })

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))

		const row = screen.getByRole('row', { name: /dotfiles/ })
		// Each row's button is named after its grant (content.grants.removeLabel).
		expect(screen.getAllByRole('button', { name: /^Remove grant / })).toHaveLength(3)
		expect(row).toContainElement(screen.getByRole('button', { name: 'Remove grant dotfiles' }))
	})

	it('removes the dotfiles grant with a TOTP code', async () => {
		let removed = false
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse({ ...windowsMachine, caps: removed ? ['inventory'] : ['inventory', 'dotfiles'] }),
			'DELETE /api/v1/machines/winbox/grants/dotfiles': () => {
				removed = true
				return jsonResponse({ ok: true })
			},
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))
		const row = screen.getByRole('row', { name: /dotfiles/ })
		fireEvent.click(within(row).getByRole('button', { name: 'Remove grant dotfiles' }))
		const dialog = screen.getByRole('dialog', { name: 'Remove dotfiles grant from winbox' })
		// Only the dialog's confirm button is named plain 'Remove grant'.
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Remove grant' }))

		await waitFor(() => {
			expect(screen.queryByRole('row', { name: /dotfiles/ })).not.toBeInTheDocument()
		})
		expect(callsTo('DELETE /api/v1/machines/winbox/grants/dotfiles')).toEqual([{ totpCode: '123456' }])
	})

	it('opens a profile from a link on its name, which the keyboard reaches', async () => {
		routeFetch({ 'GET /api/v1/machines/devbox': () => jsonResponse(linuxMachine) })
		render(
			<MemoryRouter initialEntries={['/machines/devbox']}>
				<Routes>
					<Route path="/machines/:name" element={<MachineDetail />} />
					<Route path="/profiles/:name" element={<LocationProbe />} />
				</Routes>
			</MemoryRouter>,
		)
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Profiles' }))

		const link = within(screen.getByRole('row', { name: /^dev / })).getByRole('link', { name: 'dev' })
		expect(link).toHaveAttribute('href', '/profiles/dev?machine=devbox')
		expect(screen.getByRole('link', { name: 'empty' })).toHaveAttribute('href', '/profiles/empty?machine=devbox')
		link.focus()
		expect(link).toHaveFocus()
		expectUniqueControlNames()

		fireEvent.click(link)
		expect(await screen.findByTestId('location')).toHaveTextContent(/^\/profiles\/dev\?machine=devbox$/)
	})

	it('names each hosts form\'s Dry run button and Group field after its form, keeping the visible text', async () => {
		const hostsAnswer = () => jsonResponse({ ok: true, hosts: { path: '/etc/hosts', changed: false } })
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse(windowsMachine),
			'POST /api/v1/machines/winbox/profiles/dev/apply': hostsAnswer,
			'POST /api/v1/machines/winbox/hosts/apply': hostsAnswer,
			'POST /api/v1/machines/winbox/hosts': hostsAnswer,
			'DELETE /api/v1/machines/winbox/hosts/api.local': hostsAnswer,
			'POST /api/v1/machines/winbox/hosts/web/enabled': hostsAnswer,
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))

		const dryRunApply = screen.getByRole('button', { name: 'Dry run apply' })
		const dryRunUnapply = screen.getByRole('button', { name: 'Dry run unapply' })
		expect(dryRunApply).toHaveTextContent(/^Dry run$/)
		expect(dryRunUnapply).toHaveTextContent(/^Dry run$/)
		const addGroup = screen.getByRole('textbox', { name: 'Group (add entry)' })
		const removeGroup = screen.getByRole('textbox', { name: 'Group (remove entry)' })
		const toggleGroup = screen.getByRole('textbox', { name: 'Group (enable or disable)' })
		// Each field keeps its visible label.
		expect(screen.getAllByLabelText('Group')).toEqual([addGroup, removeGroup, toggleGroup])

		// Each control acts in its own form. The forms are off while a write
		// runs (Dry run unapply needs nothing else), so each step waits for
		// the last answer.
		const settled = () => waitFor(() => {
			expect(dryRunUnapply).toBeEnabled()
		})
		fireEvent.change(screen.getByLabelText('Profile'), { target: { value: 'dev' } })
		fireEvent.click(dryRunApply)
		await settled()
		expect(callsTo('POST /api/v1/machines/winbox/profiles/dev/apply')).toEqual([{ totpCode: '', dryRun: true }])

		fireEvent.click(dryRunUnapply)
		await settled()
		expect(callsTo('POST /api/v1/machines/winbox/hosts/apply')).toEqual([{ totpCode: '', dryRun: true }])

		fireEvent.change(screen.getByLabelText('IP address'), { target: { value: '10.0.0.5' } })
		fireEvent.change(screen.getByLabelText('Hostnames (space separated)'), { target: { value: 'api.local' } })
		fireEvent.change(addGroup, { target: { value: 'api' } })
		fireEvent.click(screen.getByRole('button', { name: 'Add entry' }))
		await settled()
		expect(callsTo('POST /api/v1/machines/winbox/hosts')).toEqual([{ ip: '10.0.0.5', hostnames: ['api.local'], group: 'api' }])

		fireEvent.change(screen.getByLabelText('Hostname'), { target: { value: 'api.local' } })
		fireEvent.change(removeGroup, { target: { value: 'old' } })
		fireEvent.click(screen.getByRole('button', { name: 'Remove entry' }))
		await settled()
		expect(callsTo('DELETE /api/v1/machines/winbox/hosts/api.local')).toEqual([{ group: 'old', dryRun: false }])

		fireEvent.change(toggleGroup, { target: { value: 'web' } })
		fireEvent.click(screen.getByRole('button', { name: 'Enable group' }))
		await settled()
		expect(callsTo('POST /api/v1/machines/winbox/hosts/web/enabled')).toEqual([{ enable: true, dryRun: false }])
	})

	it('gives every control on each tab a name of its own, the grant dialog included', async () => {
		routeFetch({
			'GET /api/v1/machines/devbox': () => jsonResponse(linuxMachine),
			'GET /api/v1/machines/devbox/packages/requests': () => jsonResponse({ requests: [] }),
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		expectUniqueControlNames()

		for (const tab of ['Profiles', 'Hosts', 'Dotfiles', 'Packages', 'Grants']) {
			fireEvent.click(screen.getByRole('tab', { name: tab }))
			expectUniqueControlNames()
		}

		fireEvent.click(screen.getByRole('button', { name: 'Remove grant hosts' }))
		expect(screen.getByRole('dialog')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('lists a Remove grant action per removable grant', async () => {
		routeFetch({ 'GET /api/v1/machines/winbox': () => jsonResponse(windowsMachine) })

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))

		expect(screen.getByRole('row', { name: /inventory/ })).toBeInTheDocument()
		expect(screen.getByRole('row', { name: /hosts/ })).toBeInTheDocument()
		expect(screen.getAllByRole('button', { name: /^Remove grant / })).toHaveLength(2)
	})

	it('names each Remove grant button after its grant, keeping the visible text', async () => {
		routeFetch({ 'GET /api/v1/machines/winbox': () => jsonResponse(windowsMachine) })

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))

		for (const cap of ['inventory', 'hosts']) {
			const button = screen.getByRole('button', { name: `Remove grant ${cap}` })
			expect(screen.getByRole('row', { name: new RegExp(`^${cap} `) })).toContainElement(button)
			expect(button).toHaveTextContent(/^Remove grant$/)
		}

		// The button opens the removal of its own grant.
		fireEvent.click(screen.getByRole('button', { name: 'Remove grant hosts' }))
		expect(screen.getByRole('dialog', { name: 'Remove hosts grant from winbox' })).toBeInTheDocument()
	})

	it('survives removing the last grant: the refreshed machine has an empty caps list', async () => {
		// After the removal the hub sends `"caps": []`.
		let removed = false
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse(
				{ ...windowsMachine, caps: removed ? [] : ['inventory'] },
			),
			'DELETE /api/v1/machines/winbox/grants/inventory': () => {
				removed = true
				return jsonResponse({ ok: true })
			},
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))
		fireEvent.click(screen.getByRole('button', { name: 'Remove grant inventory' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Remove grant' }))

		await waitFor(() => {
			expect(screen.getByText('No removable grants on this machine')).toBeInTheDocument()
		})
		expect(callsTo('DELETE /api/v1/machines/winbox/grants/inventory')).toEqual([{ totpCode: '123456' }])
	})

	it('reads the machine again after each real hosts write, failed ones too, but not after a dry run', async () => {
		// The machine's next inventory: profile dev's hosts applied.
		const applied = {
			...windowsMachine,
			inventory: {
				...windowsMachine.inventory,
				hosts: { hasManagedBlock: true, groupCount: 1, appliedProfile: 'dev' },
				collectedAt: '2026-12-08T09:10:00Z',
			},
		}
		routeFetch({
			'GET /api/v1/machines/winbox': inTurn(() => jsonResponse(windowsMachine), () => jsonResponse(applied)),
			'POST /api/v1/machines/winbox/profiles/dev/apply': (init) => jsonResponse({
				ok: true,
				hosts: { path: 'C:\\Windows\\System32\\drivers\\etc\\hosts', changed: !JSON.parse(init?.body as string).dryRun },
			}),
			'POST /api/v1/machines/winbox/hosts': () => jsonResponse({ error: 'agent did not answer in time' }, 504),
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		expect(screen.getByText('Not configured')).toBeInTheDocument()

		// A dry run changes nothing on the machine: no new read.
		fireEvent.change(screen.getByLabelText('Profile'), { target: { value: 'dev' } })
		fireEvent.click(screen.getByRole('button', { name: 'Dry run apply' }))
		expect(await screen.findByText('No changes')).toBeInTheDocument()
		expect(callsTo('GET /api/v1/machines/winbox')).toHaveLength(1)

		// The real apply: the machine is read again and the summary follows.
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: 'Apply profile hosts' }))
		expect(await screen.findByText('Applied: dev')).toBeInTheDocument()
		expect(screen.getByText('1 group; this machine does not report the entries')).toBeInTheDocument()
		expect(callsTo('GET /api/v1/machines/winbox')).toHaveLength(2)
		// The tab and the write's own answer stay.
		expect(screen.getByRole('tab', { name: 'Hosts' })).toHaveAttribute('aria-selected', 'true')
		expect(screen.getByText('Changed')).toBeInTheDocument()

		// A failed add may still have landed: the machine is read again too.
		fireEvent.change(screen.getByLabelText('IP address'), { target: { value: '10.0.0.5' } })
		fireEvent.change(screen.getByLabelText('Hostnames (space separated)'), { target: { value: 'api.local' } })
		fireEvent.click(screen.getByRole('button', { name: 'Add entry' }))
		expect(await screen.findByText('agent did not answer in time')).toBeInTheDocument()
		await waitFor(() => {
			expect(callsTo('GET /api/v1/machines/winbox')).toHaveLength(3)
		})
	})

	it('clears the TOTP code after a real hosts apply and posts it once', async () => {
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse(windowsMachine),
			'POST /api/v1/machines/winbox/profiles/dev/apply': () => jsonResponse({
				ok: true,
				hosts: { path: 'C:\\Windows\\System32\\drivers\\etc\\hosts', changed: true, diff: '+ 10.0.0.5 api.local' },
			}),
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		fireEvent.change(screen.getByLabelText('Profile'), { target: { value: 'dev' } })
		const totp = screen.getByLabelText('TOTP Code')
		fireEvent.change(totp, { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: 'Apply profile hosts' }))

		expect(totp).toHaveValue('')
		expect(await screen.findByText('+ 10.0.0.5 api.local')).toBeInTheDocument()
		expect(callsTo('POST /api/v1/machines/winbox/profiles/dev/apply')).toEqual([{ totpCode: '123456', dryRun: false }])
		expect(screen.getByRole('button', { name: 'Apply profile hosts' })).toBeDisabled()
	})

	it('shows a wrong TOTP code on hosts unapply as an error, not a logout', async () => {
		const fakeLocation = { ...window.location, href: '' } as Location
		vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse(windowsMachine),
			'POST /api/v1/machines/winbox/hosts/apply': () => jsonResponse({ error: 'invalid TOTP code' }, 401),
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Hosts' }))
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '654321' } })
		fireEvent.click(screen.getByRole('button', { name: 'Unapply' }))

		expect(await screen.findByText(/Wrong or already used code \(invalid TOTP code\)/)).toBeInTheDocument()
		expect(fakeLocation.href).toBe('')
		expect(screen.getByLabelText('TOTP Code')).toHaveValue('')
	})
})

describe('MachineDetail packages (phase F)', () => {
	// A Linux machine online with an envmgr that has package requests.
	const phaseFMachine = {
		...linuxMachine,
		online: true,
		inventory: { ...linuxMachine.inventory, system: { ...linuxMachine.inventory.system, envmgrVersion: '1.0.0-beta.11' } },
	}
	const REQUESTS = 'GET /api/v1/machines/devbox/packages/requests'

	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('shows the Packages tab: the hub\'s requests, and the allow command without the grant', async () => {
		routeFetch({
			'GET /api/v1/machines/devbox': () => jsonResponse(phaseFMachine),
			[REQUESTS]: () => jsonResponse({ requests: null }),
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Packages' }))

		expect(await screen.findByText('No package requests for this machine yet.')).toBeInTheDocument()
		expect(screen.getByText('envmgr agent allow packages')).toBeInTheDocument()
		expect(screen.getByText('not found')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'New request' })).toBeDisabled()
		expect(callsTo(REQUESTS)).toHaveLength(1)
		expectUniqueControlNames()
	})

	it('reloads the machine when a package answer says the grant is gone', async () => {
		let revoked = false
		routeFetch({
			'GET /api/v1/machines/devbox': () => jsonResponse({ ...phaseFMachine, caps: revoked ? ['inventory'] : ['inventory', 'packages'] }),
			[REQUESTS]: () => jsonResponse({ requests: [] }),
			'POST /api/v1/machines/devbox/packages/options': () => {
				revoked = true
				return jsonResponse({ error: 'package requests were not granted', code: 'not_granted' }, 403)
			},
		})

		renderDetail('devbox')
		await screen.findByText('ubuntu 24.04')
		fireEvent.click(screen.getByRole('tab', { name: 'Packages' }))
		await waitFor(() => {
			expect(screen.getByRole('button', { name: 'New request' })).toBeEnabled()
		})
		fireEvent.click(screen.getByRole('button', { name: 'New request' }))

		const dialog = await screen.findByRole('dialog')
		expect(await within(dialog).findByText(/Package requests are not allowed on that machine/)).toBeInTheDocument()
		await waitFor(() => {
			expect(callsTo('GET /api/v1/machines/devbox')).toHaveLength(2)
		})
		fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		expect(screen.getByText('envmgr agent allow packages')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'New request' })).toBeDisabled()
	})

	it('lists packages among the removable grants and removes it with a TOTP code', async () => {
		let removed = false
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse({ ...windowsMachine, caps: removed ? ['inventory'] : ['inventory', 'packages'] }),
			'DELETE /api/v1/machines/winbox/grants/packages': () => {
				removed = true
				return jsonResponse({ ok: true, cancelledDrafts: 0, openRequest: 'none' })
			},
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))

		expect(screen.getByRole('row', { name: /^packages / })).toBeInTheDocument()
		expect(screen.getByText(/Removing the packages grant cancels the held requests and tries to cancel the open request of this machine/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Remove grant packages' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Remove grant' }))

		// The rows sit behind the dialog until it closes: look at hidden ones too.
		await waitFor(() => {
			expect(screen.queryByRole('row', { name: /^packages /, hidden: true })).not.toBeInTheDocument()
		})
		expect(screen.getByRole('row', { name: /^inventory /, hidden: true })).toBeInTheDocument()
		expect(callsTo('DELETE /api/v1/machines/winbox/grants/packages')).toEqual([{ totpCode: '123456' }])
		expect(screen.queryByText(/Removing the packages grant/)).not.toBeInTheDocument()
		expect(screen.getByText('The packages grant was removed.')).toBeInTheDocument()
		expect(screen.getByText('No request was open on the machine.')).toBeInTheDocument()
	})

	it('says when the packages grant removal did not reach the open request', async () => {
		let removed = false
		routeFetch({
			'GET /api/v1/machines/winbox': () => jsonResponse({ ...windowsMachine, caps: removed ? ['inventory'] : ['inventory', 'packages'] }),
			'DELETE /api/v1/machines/winbox/grants/packages': () => {
				removed = true
				return jsonResponse({ ok: true, cancelledDrafts: 2, openRequest: 'not_reached' })
			},
		})

		renderDetail('winbox')
		await screen.findByText('windows')
		fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))
		fireEvent.click(screen.getByRole('button', { name: 'Remove grant packages' }))
		const dialog = screen.getByRole('dialog')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Remove grant' }))

		const report = await screen.findByText('The packages grant was removed.')
		const alert = report.closest('[role="alert"]') as HTMLElement
		expect(alert).toHaveTextContent('2 held requests were cancelled.')
		expect(alert).toHaveTextContent('The machine was not reached: it cancels the open request when it next connects, and until then the request can still be approved there.')
		expect(alert).not.toHaveTextContent('The open request was cancelled')
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		fireEvent.click(within(alert).getByRole('button', { name: 'Dismiss' }))
		expect(screen.queryByText('The packages grant was removed.')).not.toBeInTheDocument()
	})
})
