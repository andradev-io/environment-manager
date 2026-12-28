import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, cleanup, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { DotfilesTab, SUMMARY_RELOAD_FIRST_MS, SUMMARY_RELOADS } from './DotfilesTab'
import type { InventoryResult } from '../../api/types'
import { callsTo, jsonResponse, pending, routeFetch } from '../../test-utils/fetchRoutes'
import type { RouteHandler } from '../../test-utils/fetchRoutes'
import {
	PLAN_A,
	PLAN_B,
	PLAN_COPY,
	errorAnswer,
	grantedMachine,
	inPlacePlan,
	linkAnswer,
	linkedMeanwhilePlan,
	planAnswer,
	planChangedAnswer,
	pullAnswer,
	pullUpToDate,
	repoNotGit,
	statusAnswer,
	touchedPlan,
	unlinkAnswer,
	unlinkNothing,
	unlinkPreview,
	unlinkPreviewWithoutFlag,
} from './dotfilesFixtures'

const BASE = '/api/v1/machines/devbox/dotfiles'
const STATUS = `POST ${BASE}/status`
const PLAN = `POST ${BASE}/plan`
const PULL = `POST ${BASE}/pull`
const LINK = `POST ${BASE}/link`
const UNLINK = `POST ${BASE}/unlink`

type Inventory = typeof grantedMachine.inventory

interface TabOptions {
	online?: boolean
	role?: string
	caps?: string[]
	inventory?: Inventory | Record<string, unknown> | null
}

function renderTab(options: TabOptions = {}) {
	const onChanged = vi.fn()
	const tab = (inventory: TabOptions['inventory']) => (
		<DotfilesTab
			machine="devbox"
			online={options.online ?? true}
			role={options.role ?? 'rw'}
			caps={options.caps ?? ['inventory', 'dotfiles']}
			inventory={inventory as unknown as InventoryResult | null}
			onChanged={onChanged}
		/>
	)
	const view = render(tab(options.inventory === undefined ? grantedMachine.inventory : options.inventory))
	// rerender hands the mounted tab another inventory, as a reload of the
	// machine does.
	return { onChanged, rerender: (inventory: TabOptions['inventory']) => view.rerender(tab(inventory)) }
}

function withDetail(detail: Record<string, unknown>): Inventory {
	return {
		...grantedMachine.inventory,
		dotfiles: { ...grantedMachine.inventory.dotfiles, detail: { ...grantedMachine.inventory.dotfiles.detail, ...detail } },
	}
}

// A Windows machine: no distro fields (omitempty).
function windowsInventory() {
	return {
		...grantedMachine.inventory,
		system: { os: 'windows', arch: 'amd64', hostname: 'WINBOX', envmgrVersion: '1.0.0-beta.12', shells: null },
	}
}

function button(name: string | RegExp) {
	return screen.getByRole('button', { name })
}

// The value shown beside a label of the summary's facts.
function summaryValue(label: string): string | null | undefined {
	return screen.getByText(label).nextElementSibling?.textContent
}

function stubLocation(): Location {
	const fakeLocation = { ...window.location, href: '' } as Location
	vi.spyOn(window, 'location', 'get').mockReturnValue(fakeLocation)
	return fakeLocation
}

// The inputs a dialog holds: the plan dialog may hold the TOTP field only
// (the mode switch is a group of buttons); the others hold none.
function inputsIn(dialog: HTMLElement): Element[] {
	return Array.from(dialog.querySelectorAll('input, textarea, select, [contenteditable="true"]'))
}

async function openPlan(routes: Record<string, RouteHandler>) {
	routeFetch(routes)
	const view = renderTab()
	fireEvent.click(button('Show plan / Link'))
	const dialog = await screen.findByRole('dialog')
	await within(dialog).findByTestId('dotfiles-plan-id')
	return { ...view, dialog }
}

describe('DotfilesTab banners', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('shows the actions of a ready machine and no banner', () => {
		routeFetch({})
		renderTab()

		for (const name of ['Check status', 'Pull', 'Show plan / Link', 'Unlink']) {
			expect(button(name)).toBeEnabled()
		}
		expect(screen.queryByRole('alert')).not.toBeInTheDocument()
	})

	it('disables every action while the machine is offline', () => {
		routeFetch({})
		renderTab({ online: false })

		expect(screen.getByText(/This machine is offline/)).toBeInTheDocument()
		for (const name of ['Check status', 'Pull', 'Show plan / Link', 'Unlink']) {
			expect(button(name)).toBeDisabled()
		}
	})

	it('shows the allow command with a copy button and no action without the grant', async () => {
		routeFetch({})
		const writeText = vi.fn().mockResolvedValue(undefined)
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
		renderTab({ caps: ['inventory'] })

		expect(screen.getByText(/Dotfiles control is off for this machine/)).toBeInTheDocument()
		expect(screen.getByText('envmgr agent allow dotfiles')).toBeInTheDocument()
		expect(screen.queryByText(/update envmgr/i)).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Check status' })).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Pull' })).not.toBeInTheDocument()

		fireEvent.click(button('Copy'))
		await waitFor(() => {
			expect(writeText).toHaveBeenCalledWith('envmgr agent allow dotfiles')
		})
		expect(await screen.findByText('Copied')).toBeInTheDocument()
	})

	it('says to update envmgr instead of the allow command for a version below MIN_DOTFILES_VERSION', () => {
		routeFetch({})
		const old = { ...grantedMachine.inventory, system: { ...grantedMachine.inventory.system, envmgrVersion: '1.0.0-beta.10' } }
		renderTab({ caps: ['inventory'], inventory: old })

		expect(screen.getByText(/Update envmgr on this machine: it reports envmgr 1\.0\.0-beta\.10/)).toBeInTheDocument()
		expect(screen.queryByText('envmgr agent allow dotfiles')).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Check status' })).not.toBeInTheDocument()
	})

	it('adds the update advice to the allow hint when the version is unknown', () => {
		routeFetch({})
		renderTab({ caps: [], inventory: null })

		expect(screen.getByText('envmgr agent allow dotfiles')).toBeInTheDocument()
		expect(screen.getByText(/If that command is missing there, update envmgr/)).toBeInTheDocument()
	})

	it('says to update envmgr when the machine does not know the operation, and keeps only Check status', async () => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer('update envmgr on this machine', 'unknown_operation'), 409) })
		const { onChanged } = renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findAllByText(/Update envmgr on this machine/)).not.toHaveLength(0)
		expect(button('Check status')).toBeEnabled()
		expect(screen.queryByRole('button', { name: 'Pull' })).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it('shows the no-repository banner from the inventory, with Check status only', () => {
		routeFetch({})
		renderTab({ inventory: { ...grantedMachine.inventory, dotfiles: { registered: false, linksOk: 0, linksBroken: 0 } } })

		expect(screen.getByText(/No dotfiles repository is registered there\. Register or clone one there with `envmgr dotfiles`/)).toBeInTheDocument()
		expect(button('Check status')).toBeEnabled()
		expect(screen.queryByRole('button', { name: 'Show plan / Link' })).not.toBeInTheDocument()
	})

	it('shows the no-repository banner from a status answer', async () => {
		routeFetch({ [STATUS]: () => jsonResponse({ machine: 'devbox', registered: false, entries: null, counts: { total: 0, inPlace: 0, notInPlace: 0 } }) })
		renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findByText(/Register or clone one there with `envmgr dotfiles`/)).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Pull' })).not.toBeInTheDocument()
	})

	it('shows the repository-refused banner', async () => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer('the registered folder breaks a safety rule', 'repo_refused'), 409) })
		renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findByText(/register another there with `envmgr dotfiles register`/)).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Pull' })).not.toBeInTheDocument()
	})

	it('offers only Check status on a read-only machine', () => {
		routeFetch({})
		renderTab({ role: 'ro' })

		expect(screen.getByText(/read-only for this parent: only Check status/)).toBeInTheDocument()
		expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(['Check status'])
	})

	it('shows the privileged banner naming the hosts trade-off', async () => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer('the agent runs privileged', 'privileged'), 409) })
		renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findByText(/runs as administrator or root, so dotfiles control is off\. On Windows, update envmgr there .* hosts editing and dotfiles then work together/)).toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Show plan / Link' })).not.toBeInTheDocument()
	})

	// The hub answers busy both while the machine has a dotfiles job in hand
	// and while its job queue is full: the one text says either.
	it.each([
		['busy with a dotfiles change', 'busy', 'the machine is busy with a dotfiles change; try again'],
		['busy with a full job queue', 'busy', 'the machine is busy; try again'],
		['locked', 'locked', 'another dotfiles operation is running there'],
	])('says try again once while the machine is %s and keeps the actions', async (_name, code, hubText) => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer(hubText, code), 409) })
		renderTab()

		fireEvent.click(button('Check status'))

		// The banner says it; the status failure does not say it again.
		expect(await screen.findAllByText(/The machine is busy with another dotfiles change or other jobs; try again\./)).toHaveLength(1)
		expect(screen.getAllByRole('alert')).toHaveLength(1)
		expect(button('Pull')).toBeEnabled()
		expect(button('Show plan / Link')).toBeEnabled()
	})

	// The failure's own line is left out: the banner explains the refusal
	// (for not_implemented the banner is that very line).
	it.each([
		['privileged', 409, 'The agent there runs as administrator or root, so dotfiles control is off.', 0],
		['not_implemented', 501, 'This parent does not serve remote dotfiles yet; update envmgr on the parent.', 1],
		['no_repository', 409, 'No dotfiles repository is registered there.', 0],
		['read_only', 403, 'This machine is read-only for this parent.', 0],
	])('shows a lasting refusal (%s) once, in its banner', async (code, httpStatus, failureLine, copies) => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer('the hub text', code), httpStatus) })
		renderTab()

		fireEvent.click(button('Check status'))

		await waitFor(() => expect(callsTo(STATUS)).toHaveLength(1))
		await waitFor(() => expect(button('Check status')).toBeEnabled())
		expect(screen.getAllByRole('alert')).toHaveLength(1)
		expect(screen.queryAllByText(failureLine)).toHaveLength(copies)
	})

	it('still shows a later failure that the banner does not say', async () => {
		let calls = 0
		routeFetch({
			[STATUS]: () => {
				calls += 1
				return calls === 1
					? jsonResponse(errorAnswer('the agent runs privileged', 'privileged'), 409)
					: jsonResponse(errorAnswer('the machine is busy with a dotfiles change; try again', 'busy'), 409)
			},
		})
		renderTab()
		fireEvent.click(button('Check status'))
		expect(await screen.findByText(/hosts editing and dotfiles then work together/)).toBeInTheDocument()

		fireEvent.click(button('Check status'))

		expect(await screen.findAllByText('The machine is busy with another dotfiles change or other jobs; try again.')).toHaveLength(1)
		expect(screen.getByText(/hosts editing and dotfiles then work together/)).toBeInTheDocument()
	})

	// A lasting refusal holds until a call succeeds: a later failure that
	// says nothing about it (busy, offline, a timeout, no answer) leaves it.
	it.each([
		['busy', () => jsonResponse(errorAnswer('the machine is busy with a dotfiles change; try again', 'busy'), 409)],
		['locked', () => jsonResponse(errorAnswer('another dotfiles operation is running there', 'locked'), 409)],
		['offline', () => jsonResponse(errorAnswer('agent is offline', 'offline'), 409)],
		['timeout', () => jsonResponse(errorAnswer('agent did not answer in time', 'timeout'), 504)],
		['not_delivered', () => jsonResponse(errorAnswer('the machine did not take the job in time', 'not_delivered'), 504)],
		['no answer', () => {
			throw new TypeError('Failed to fetch')
		}],
	])('keeps a lasting refusal when a later status fails with %s', async (_name, later) => {
		let calls = 0
		routeFetch({
			[STATUS]: () => {
				calls += 1
				return calls === 1 ? jsonResponse(errorAnswer('the agent runs privileged', 'privileged'), 409) : later()
			},
		})
		renderTab()

		fireEvent.click(button('Check status'))
		expect(await screen.findByText(/hosts editing and dotfiles then work together/)).toBeInTheDocument()

		fireEvent.click(button('Check status'))
		await waitFor(() => expect(callsTo(STATUS)).toHaveLength(2))
		await waitFor(() => expect(button('Check status')).toBeEnabled())

		expect(screen.getByText(/hosts editing and dotfiles then work together/)).toBeInTheDocument()
		for (const name of ['Pull', 'Show plan / Link', 'Unlink']) {
			expect(screen.queryByRole('button', { name })).not.toBeInTheDocument()
		}
	})

	it('replaces a lasting refusal with a newer lasting refusal', async () => {
		let calls = 0
		routeFetch({
			[STATUS]: () => {
				calls += 1
				return calls === 1
					? jsonResponse(errorAnswer('the agent runs privileged', 'privileged'), 409)
					: jsonResponse(errorAnswer('the registered folder breaks a safety rule', 'repo_refused'), 409)
			},
		})
		renderTab()

		fireEvent.click(button('Check status'))
		expect(await screen.findByText(/hosts editing and dotfiles then work together/)).toBeInTheDocument()
		fireEvent.click(button('Check status'))

		expect(await screen.findByText(/register another there with `envmgr dotfiles register`/)).toBeInTheDocument()
		expect(screen.queryByText(/hosts editing and dotfiles then work together/)).not.toBeInTheDocument()
		expect(screen.queryByRole('button', { name: 'Pull' })).not.toBeInTheDocument()
	})

	it('clears a refusal banner when a later status succeeds', async () => {
		let privileged = true
		routeFetch({
			[STATUS]: () => (privileged ? jsonResponse(errorAnswer('privileged', 'privileged'), 409) : jsonResponse(statusAnswer)),
		})
		renderTab()

		fireEvent.click(button('Check status'))
		expect(await screen.findByText(/hosts editing and dotfiles then work together/)).toBeInTheDocument()

		privileged = false
		fireEvent.click(button('Check status'))
		expect(await screen.findByText('3 entries: 1 in place, 2 not in place')).toBeInTheDocument()
		expect(screen.queryByText(/hosts editing and dotfiles then work together/)).not.toBeInTheDocument()
		expect(button('Pull')).toBeEnabled()
	})
})

describe('DotfilesTab summary and status', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('shows the inventory summary with behind and ahead since the last fetch', () => {
		routeFetch({})
		renderTab()

		expect(screen.getByText('7')).toBeInTheDocument()
		expect(screen.getByText('Behind / ahead since the last fetch')).toBeInTheDocument()
		expect(screen.getByText('2 behind, 1 ahead (since the last fetch)')).toBeInTheDocument()
		expect(screen.getByText('origin/main')).toBeInTheDocument()
		expect(screen.getByText('Not in place')).toBeInTheDocument()
	})

	it('shows the not-in-place count the machine sent, and says when it did not count it', () => {
		routeFetch({})
		renderTab()
		expect(summaryValue('Not in place')).toBe('2')
		cleanup()

		// The machine leaves notInPlace out when it did not count the entries
		// (too many of them, or its time ran out): not counted, never 0.
		const detail = { branch: 'main', head: '3f2a9c1d0e4b', upstream: 'origin/main', ahead: 1, behind: 2, dirty: 0 }
		renderTab({ inventory: { ...grantedMachine.inventory, dotfiles: { ...grantedMachine.inventory.dotfiles, detail } } })

		expect(summaryValue('Not in place')).toBe('not counted')
		expect(summaryValue('Behind / ahead since the last fetch')).toBe('2 behind, 1 ahead (since the last fetch)')
	})

	it('says the registered folder is not a git repository instead of git facts, and turns Pull off', () => {
		routeFetch({})
		// The git fields as a machine may still send them for such a folder.
		renderTab({ inventory: withDetail({ branch: '', head: '', upstream: '', ahead: 0, behind: 0, dirty: 0, notGit: true }) })

		expect(screen.getByText('The registered folder is not a git repository.')).toBeInTheDocument()
		for (const text of ['HEAD', 'Upstream', 'Behind / ahead since the last fetch', 'Local changes', '(no commit yet)', '(none)']) {
			expect(screen.queryByText(text), text).not.toBeInTheDocument()
		}
		expect(summaryValue('Not in place')).toBe('2')
		expect(button('Pull')).toBeDisabled()
		expect(screen.getByText('Pull is off: the registered folder there is not a git repository.')).toBeInTheDocument()
		expect(button('Show plan / Link')).toBeEnabled()
		expect(button('Unlink')).toBeEnabled()
	})

	it('keeps the git facts and Pull of an older machine that does not say notGit', () => {
		routeFetch({})
		renderTab({ inventory: withDetail({ branch: '', head: '', upstream: '', ahead: 0, behind: 0, dirty: 0 }) })

		expect(screen.queryByText('The registered folder is not a git repository.')).not.toBeInTheDocument()
		expect(summaryValue('HEAD')).toBe('(no commit yet)')
		expect(summaryValue('Upstream')).toBe('(none)')
		expect(button('Pull')).toBeEnabled()
		expect(screen.queryByText(/Pull is off/)).not.toBeInTheDocument()
	})

	it('follows the last status on whether the folder is a git repository', async () => {
		let calls = 0
		routeFetch({
			[STATUS]: () => {
				calls += 1
				return jsonResponse(calls === 1 ? { ...statusAnswer, repo: repoNotGit } : statusAnswer)
			},
		})
		renderTab()
		expect(button('Pull')).toBeEnabled()

		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')
		await waitFor(() => expect(button('Check status')).toBeEnabled())
		expect(button('Pull')).toBeDisabled()
		expect(screen.getByText('Pull is off: the registered folder there is not a git repository.')).toBeInTheDocument()

		// git init ran there meanwhile: the next status says git again.
		fireEvent.click(button('Check status'))
		await waitFor(() => expect(callsTo(STATUS)).toHaveLength(2))
		await waitFor(() => expect(button('Pull')).toBeEnabled())
		expect(screen.queryByText(/Pull is off/)).not.toBeInTheDocument()
	})

	it('runs a status and lists the entries by state, with the repository since the last fetch', async () => {
		routeFetch({ [STATUS]: () => jsonResponse(statusAnswer) })
		renderTab({ inventory: { ...grantedMachine.inventory, dotfiles: { registered: true, linksOk: 7, linksBroken: 1 } } })

		fireEvent.click(button('Check status'))

		expect(await screen.findByText('3 entries: 1 in place, 2 not in place')).toBeInTheDocument()
		expect(callsTo(STATUS)).toEqual([{}])
		expect(screen.getByText('2 behind, 0 ahead (since the last fetch)')).toBeInTheDocument()
		const rows = screen.getAllByRole('row').slice(1)
		expect(rows).toHaveLength(3)
		expect(within(rows[0]).getByText('~/.bashrc')).toBeInTheDocument()
		expect(within(rows[0]).getByText('Linked')).toBeInTheDocument()
		expect(within(rows[1]).getByText('~/.gitconfig')).toBeInTheDocument()
		expect(within(rows[1]).getByText('$HOME/.gitconfig')).toBeInTheDocument()
		expect(within(rows[1]).getByText('Something is in the way')).toBeInTheDocument()
		expect(within(rows[2]).getByText('motd')).toBeInTheDocument()
		expect(within(rows[2]).getByText('/etc/motd')).toBeInTheDocument()
		expect(within(rows[2]).getByText('Refused by a safety rule')).toBeInTheDocument()
	})

	// A failed read changed nothing on the machine: the codes that say its
	// record may have changed (grant, presence, enrollment, envmgr, a read
	// that ran out of time) reload it, and none marks the status it shows.
	it.each([
		['not_granted', 403, true],
		['offline', 409, true],
		['not_found', 404, true],
		['unknown_operation', 409, true],
		['timeout', 504, true],
		['not_delivered', 504, false],
		['busy', 409, false],
		['locked', 409, false],
	])('keeps the shown status current after a later status answered %s', async (code, httpStatus, reloads) => {
		let calls = 0
		routeFetch({
			[STATUS]: () => {
				calls += 1
				return calls === 1 ? jsonResponse(statusAnswer) : jsonResponse(errorAnswer('the hub text', code), httpStatus)
			},
		})
		const { onChanged } = renderTab()
		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')

		fireEvent.click(button('Check status'))
		await waitFor(() => expect(callsTo(STATUS)).toHaveLength(2))
		await waitFor(() => expect(button('Check status')).toBeEnabled())

		expect(onChanged).toHaveBeenCalledTimes(reloads ? 1 : 0)
		expect(screen.getByText('3 entries: 1 in place, 2 not in place')).toBeInTheDocument()
		expect(screen.queryByText(/Something changed on the machine since this status/)).not.toBeInTheDocument()
	})
})

describe('DotfilesTab summary after a change', () => {
	const CHANGED = 'Something changed on the machine since this summary; it updates when the machine sends its next inventory.'
	const STOPPED = 'Something changed on the machine since this summary, and no newer inventory has come in yet: reload this page later to see it.'
	// The machine's next inventory, collected after the change.
	const fresher = { ...grantedMachine.inventory, collectedAt: '2026-12-09T09:01:00Z' }
	// An inventory the machine collected after the one first shown but
	// before the action being tested answered.
	const movedMeanwhile = { ...grantedMachine.inventory, collectedAt: '2026-12-09T09:00:30Z' }

	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})

	async function pullOnce() {
		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))
		await screen.findByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')
		// Let the tab's effects run, as a browser does right after it paints.
		await act(async () => {})
	}

	function wait(ms: number) {
		act(() => {
			vi.advanceTimersByTime(ms)
		})
	}

	it('marks the summary out of date after a pull and reloads the machine until a newer inventory arrives', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		routeFetch({ [PULL]: () => jsonResponse(pullAnswer) })
		const { onChanged, rerender } = renderTab()
		expect(screen.queryByText(CHANGED)).not.toBeInTheDocument()

		await pullOnce()

		expect(onChanged).toHaveBeenCalledTimes(1)
		expect(screen.getByText(CHANGED)).toBeInTheDocument()

		// The reload brought back the inventory from before the pull: the
		// tab asks again later, each time twice as late.
		rerender({ ...grantedMachine.inventory })
		wait(SUMMARY_RELOAD_FIRST_MS)
		expect(onChanged).toHaveBeenCalledTimes(2)
		wait(SUMMARY_RELOAD_FIRST_MS)
		expect(onChanged).toHaveBeenCalledTimes(2)
		wait(SUMMARY_RELOAD_FIRST_MS)
		expect(onChanged).toHaveBeenCalledTimes(3)
		expect(screen.getByText(CHANGED)).toBeInTheDocument()

		// The machine's fresh inventory: the notice goes and the reloads stop.
		rerender(fresher)
		expect(screen.queryByText(CHANGED)).not.toBeInTheDocument()
		wait(SUMMARY_RELOAD_FIRST_MS * 2 ** SUMMARY_RELOADS)
		expect(onChanged).toHaveBeenCalledTimes(3)
	})

	it('stops reloading after a bounded number of tries and keeps a notice that says so', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		routeFetch({ [PULL]: () => jsonResponse(pullAnswer) })
		const { onChanged } = renderTab()

		await pullOnce()
		for (let i = 0; i < SUMMARY_RELOADS - 1; i++) {
			wait(SUMMARY_RELOAD_FIRST_MS * 2 ** i)
		}
		expect(screen.getByText(CHANGED)).toBeInTheDocument()
		wait(SUMMARY_RELOAD_FIRST_MS * 2 ** (SUMMARY_RELOADS - 1))

		expect(onChanged).toHaveBeenCalledTimes(1 + SUMMARY_RELOADS)
		wait(60 * 60_000)
		expect(onChanged).toHaveBeenCalledTimes(1 + SUMMARY_RELOADS)
		// The tab no longer reloads by itself: the notice no longer says the
		// summary updates on the machine's next inventory.
		expect(screen.queryByText(CHANGED)).not.toBeInTheDocument()
		expect(screen.getByText(STOPPED)).toBeInTheDocument()
	})

	it('drops the notice when a later reload brings a newer inventory after the tab stopped reloading', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		routeFetch({ [PULL]: () => jsonResponse(pullAnswer) })
		const { rerender } = renderTab()

		await pullOnce()
		for (let i = 0; i < SUMMARY_RELOADS; i++) {
			wait(SUMMARY_RELOAD_FIRST_MS * 2 ** i)
		}
		expect(screen.getByText(STOPPED)).toBeInTheDocument()

		// Another action, or the Retry of a failed read, reloads the machine.
		rerender(fresher)
		expect(screen.queryByText(STOPPED)).not.toBeInTheDocument()
		expect(screen.queryByText(CHANGED)).not.toBeInTheDocument()
	})

	it('clears the notice at once when the first reload already brings the fresh inventory', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		routeFetch({ [PLAN]: () => jsonResponse(planAnswer()), [LINK]: () => jsonResponse(linkAnswer) })
		const { onChanged, rerender } = renderTab()
		fireEvent.click(button('Show plan / Link'))
		const dialog = await screen.findByRole('dialog')
		await within(dialog).findByTestId('dotfiles-plan-id')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))
		await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
		expect(screen.getByText(CHANGED)).toBeInTheDocument()

		rerender(fresher)

		expect(screen.queryByText(CHANGED)).not.toBeInTheDocument()
		wait(SUMMARY_RELOAD_FIRST_MS * 2 ** SUMMARY_RELOADS)
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	// A reload that lands while the action runs (a follow-up of an earlier
	// change) shows an inventory collected before this change: the mark
	// compares against the inventory on screen when the answer came, not the
	// one shown when the action started.
	it('marks the summary after a link when the shown inventory moved while the link ran', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		let release: (r: Response) => void = () => {}
		routeFetch({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => new Promise<Response>((resolve) => {
				release = resolve
			}),
		})
		const { onChanged, rerender } = renderTab()
		fireEvent.click(button('Show plan / Link'))
		const dialog = await screen.findByRole('dialog')
		await within(dialog).findByTestId('dotfiles-plan-id')
		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))
		await waitFor(() => expect(callsTo(LINK)).toHaveLength(1))

		rerender(movedMeanwhile)
		release(jsonResponse(linkAnswer))
		await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
		await act(async () => {})

		expect(screen.getByText(CHANGED)).toBeInTheDocument()
		wait(SUMMARY_RELOAD_FIRST_MS)
		expect(onChanged).toHaveBeenCalledTimes(2)
	})

	it('marks the summary after a pull when the shown inventory moved while the pull ran', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		let release: (r: Response) => void = () => {}
		routeFetch({
			[PULL]: () => new Promise<Response>((resolve) => {
				release = resolve
			}),
		})
		const { onChanged, rerender } = renderTab()
		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))
		await waitFor(() => expect(callsTo(PULL)).toHaveLength(1))

		rerender(movedMeanwhile)
		release(jsonResponse(pullAnswer))
		await screen.findByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')
		await act(async () => {})

		expect(screen.getByText(CHANGED)).toBeInTheDocument()
		wait(SUMMARY_RELOAD_FIRST_MS)
		expect(onChanged).toHaveBeenCalledTimes(2)
	})

	it.each([
		['an up-to-date pull', () => jsonResponse(pullUpToDate), 'Already up to date.'],
		['a refused pull', () => jsonResponse(errorAnswer('pull refused: the repository has local changes', 'repo_dirty'), 409), 'Pull refused: the repository has local changes.'],
		['a pull that never reached the machine', () => jsonResponse(errorAnswer('the machine did not take the job in time; nothing was changed', 'not_delivered'), 504), 'The machine did not take the job in time; nothing was changed.'],
	])('leaves the summary alone after %s and a status: nothing changed there', async (_name, answer, text) => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		routeFetch({ [STATUS]: () => jsonResponse(statusAnswer), [PULL]: answer })
		const { onChanged } = renderTab()

		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')
		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))
		await screen.findByText(text)

		wait(SUMMARY_RELOAD_FIRST_MS * 2 ** SUMMARY_RELOADS)
		expect(onChanged).not.toHaveBeenCalled()
		expect(screen.queryByText(CHANGED)).not.toBeInTheDocument()
	})
})

describe('DotfilesTab pull', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('says what a pull changes in link mode, pulls, shows from and to, and offers the plan', async () => {
		routeFetch({
			[PULL]: () => jsonResponse(pullAnswer),
			[PLAN]: () => jsonResponse(planAnswer()),
		})
		const { onChanged } = renderTab()

		fireEvent.click(button('Pull'))
		const dialog = screen.getByRole('dialog')
		expect(within(dialog).getByText(
			'Files linked from this repository on that machine show the pulled content as soon as the pull ends; copies change only at the next link.',
		)).toBeInTheDocument()
		expect(callsTo(PULL)).toEqual([])
		expect(inputsIn(dialog)).toEqual([])

		fireEvent.click(within(dialog).getByRole('button', { name: 'Pull' }))

		expect(await within(dialog).findByText('Pulled: 3f2a9c1d0e4b → 9b1c0d2e3f4a')).toBeInTheDocument()
		expect(callsTo(PULL)).toEqual([{}])
		expect(onChanged).toHaveBeenCalledTimes(1)

		fireEvent.click(within(dialog).getByRole('button', { name: 'Show plan' }))
		const planDialog = await screen.findByRole('dialog', { name: /Plan and link dotfiles on devbox/ })
		expect(await within(planDialog).findByText(PLAN_A)).toBeInTheDocument()
		expect(callsTo(PLAN)).toEqual([{ mode: 'link' }])
	})

	// A branch with no commit before the pull: HEAD was empty, which the
	// machine may send as is or as git's null id.
	it.each([
		['empty', ''],
		["git's null id", '000000000000'],
	])('says the branch had no commit yet when the pull started from none (%s)', async (_name, from) => {
		routeFetch({ [PULL]: () => jsonResponse({ ...pullAnswer, pulled: { from, to: '9b1c0d2e3f4a' } }) })
		const { onChanged } = renderTab()

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('Pulled: (no commit yet) → 9b1c0d2e3f4a')).toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it('says already up to date and reloads nothing when HEAD did not move', async () => {
		routeFetch({ [PULL]: () => jsonResponse(pullUpToDate) })
		const { onChanged } = renderTab()

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('Already up to date.')).toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('shows a refused pull by its code, never by the text that came with it', async () => {
		routeFetch({ [PULL]: () => jsonResponse(errorAnswer('/home/alice/dotfiles: 3 local changes', 'repo_dirty'), 409) })
		renderTab()

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('Pull refused: the repository has local changes.')).toBeInTheDocument()
		expect(screen.queryByText(/alice/)).not.toBeInTheDocument()
	})

	it('reloads nothing after a refused pull: nothing ran', async () => {
		routeFetch({ [PULL]: () => jsonResponse(errorAnswer('pull refused: the branch has no upstream', 'no_upstream'), 409) })
		const { onChanged } = renderTab()

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('Pull refused: the branch has no upstream branch.')).toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
	})

	it.each([
		['git_failed', 502, 'git pull failed; see the agent log on that machine.'],
		['git_timeout', 502, 'git pull did not finish; see the agent log on that machine.'],
		['invalid_answer', 502, 'The machine sent an invalid answer.'],
	])('marks the status stale and reloads the machine after a pull answered %s', async (code, status, text) => {
		routeFetch({
			[STATUS]: () => jsonResponse(statusAnswer),
			[PULL]: () => jsonResponse(errorAnswer('git pull failed', code), status),
		})
		const { onChanged } = renderTab()
		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')
		expect(screen.queryByText(/Something changed on the machine since this status/)).not.toBeInTheDocument()

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText(text)).toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
		expect(screen.getByText(/Something changed on the machine since this status/)).toBeInTheDocument()
	})

	it('marks nothing stale and reloads nothing when a pull never reached the machine', async () => {
		routeFetch({
			[STATUS]: () => jsonResponse(statusAnswer),
			[PULL]: () => jsonResponse(errorAnswer('the machine did not take the job in time; nothing was changed', 'not_delivered'), 504),
		})
		const { onChanged } = renderTab()
		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('The machine did not take the job in time; nothing was changed.')).toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
		expect(screen.queryByText(/Something changed on the machine since this status/)).not.toBeInTheDocument()
	})

	it('marks the status stale and reloads the machine when a pull got no answer', async () => {
		routeFetch({
			[STATUS]: () => jsonResponse(statusAnswer),
			[PULL]: () => {
				throw new TypeError('Failed to fetch')
			},
		})
		const { onChanged } = renderTab()
		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('Failed to fetch')).toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
		expect(screen.getByText(/Something changed on the machine since this status/)).toBeInTheDocument()
	})

	it('turns Pull off with a hint while the repository has local changes', () => {
		routeFetch({})
		renderTab({ inventory: withDetail({ dirty: 2 }) })

		expect(button('Pull')).toBeDisabled()
		expect(screen.getByText(/Pull is off: the repository there has local changes/)).toBeInTheDocument()
		expect(screen.getByText('2 changed tracked files')).toBeInTheDocument()
		expect(button('Show plan / Link')).toBeEnabled()
	})
})

describe('DotfilesTab plan and link', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('shows the plan with its id, links it with a TOTP code and shows the result', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(linkAnswer),
		})

		expect(callsTo(PLAN)).toEqual([{ mode: 'link' }])
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_A)
		expect(within(dialog).getByText('2 to change, 1 in place, 0 skipped, 1 refused')).toBeInTheDocument()
		expect(within(dialog).getAllByText('Will link')).toHaveLength(2)
		expect(within(dialog).getByText('Nothing to do')).toBeInTheDocument()
		expect(within(dialog).getByText('✓ .gitconfig.envmgr-bak-20261209-101500')).toBeInTheDocument()
		expect(within(dialog).getByText('A safety rule refused the destination or the source.')).toBeInTheDocument()

		const link = within(dialog).getByRole('button', { name: 'Link' })
		const totp = within(dialog).getByLabelText('TOTP Code')
		expect(link).toBeDisabled()
		fireEvent.change(totp, { target: { value: '12a3456789' } })
		expect(totp).toHaveValue('123456')
		expect(link).toBeEnabled()
		fireEvent.click(link)

		expect(totp).toHaveValue('')
		expect(await within(dialog).findByText(
			'Done: 1 changed, 1 already in place, 0 skipped; 2 entries failed. The causes are in the agent log on that machine.',
		)).toBeInTheDocument()
		expect(callsTo(LINK)).toEqual([{ planId: PLAN_A, mode: 'link', totpCode: '123456' }])
		expect(within(dialog).getByText('Linked')).toBeInTheDocument()
		expect(within(dialog).getAllByText('Failed')).toHaveLength(2)
		expect(within(dialog).getByText('It changed between the check and the write; nothing was overwritten.')).toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Link' })).not.toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it.each([
		[
			'every entry failed',
			[{ src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', op: 'failed', reason: 'changed_since_checked', failed: true }],
			{ changed: 0, ok: 0, skipped: 0, failed: 1 },
			'Nothing was done: 1 entry failed. The causes are in the agent log on that machine.',
		],
		[
			'no entry failed',
			[
				{ src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', op: 'ok' },
				{ src: 'git/.gitconfig', dest: '$HOME/.gitconfig', target: '~/.gitconfig', op: 'linked', backup: '.gitconfig.envmgr-bak-20261209-101500' },
				{ src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', op: 'linked' },
			],
			{ changed: 2, ok: 1, skipped: 0, failed: 0 },
			'Done: 2 changed, 1 already in place, 0 skipped.',
		],
	])('reports a link where %s by its counts', async (_name, entries, counts, text) => {
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse({ ...linkAnswer, entries, counts }),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(text)).toBeInTheDocument()
		expect(within(dialog).queryByText(/the others were done/)).not.toBeInTheDocument()
	})

	it('replaces the plan on plan_changed, marks the rows that differ and asks for a new code', async () => {
		let attempt = 0
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => {
				attempt += 1
				return attempt === 1 ? jsonResponse(planChangedAnswer(), 409) : jsonResponse({ ...linkAnswer, planId: PLAN_B })
			},
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/The plan changed; review the new plan/)).toBeInTheDocument()
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_B)
		expect(within(dialog).queryByText(PLAN_A)).not.toBeInTheDocument()

		const rows = within(dialog).getAllByRole('row').slice(1)
		expect(rows.map((r) => r.getAttribute('data-changed'))).toEqual([null, null, 'true', null])
		expect(within(rows[2]).getByText('Changed')).toBeInTheDocument()
		expect(within(rows[2]).getByText('✓ config.envmgr-bak-20261209-101530')).toBeInTheDocument()
		// ~/.gitconfig's backup carries the new plan's time, yet nothing about
		// it changed: it is not marked.
		expect(within(rows[1]).getByText('✓ .gitconfig.envmgr-bak-20261209-101530')).toBeInTheDocument()
		expect(within(rows[1]).queryByText('Changed')).not.toBeInTheDocument()
		expect(within(dialog).getByText(
			'The plan changed; review the new plan. Rows marked Changed differ from the plan you saw. Enter a new code to link.',
		)).toBeInTheDocument()

		const totp = within(dialog).getByLabelText('TOTP Code')
		expect(totp).toHaveValue('')
		expect(within(dialog).getByRole('button', { name: 'Link' })).toBeDisabled()

		fireEvent.change(totp, { target: { value: '222222' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		await within(dialog).findByText(/2 entries failed/)
		expect(callsTo(LINK)).toEqual([
			{ planId: PLAN_A, mode: 'link', totpCode: '111111' },
			{ planId: PLAN_B, mode: 'link', totpCode: '222222' },
		])
	})

	it('marks no row and says the change is not listed when only backup times differ', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(planChangedAnswer(touchedPlan), 409),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/No row differs from the plan you saw: what changed is not listed/)).toBeInTheDocument()
		expect(within(dialog).queryByText(/Rows marked Changed/)).not.toBeInTheDocument()
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_B)
		const rows = within(dialog).getAllByRole('row').slice(1)
		expect(rows.map((r) => r.getAttribute('data-changed'))).toEqual([null, null, null, null])
		expect(within(dialog).queryByText('Changed')).not.toBeInTheDocument()
		expect(within(rows[1]).getByText('✓ .gitconfig.envmgr-bak-20261209-101530')).toBeInTheDocument()
		expect(within(dialog).getByLabelText('TOTP Code')).toHaveValue('')
		// Nothing was written: the machine is not reloaded.
		expect(onChanged).not.toHaveBeenCalled()
	})

	// The person at the machine linked meantime (rows marked), or the
	// manifest lost the entries left to link (no row differs): the new plan
	// has nothing to change, so no code is asked for.
	it.each([
		['linked meantime', linkedMeanwhilePlan, 'The plan changed; review the new plan. Rows marked Changed differ from the plan you saw.'],
		['entries removed', { ...inPlacePlan, planId: PLAN_B }, 'The plan changed; review the new plan. No row differs from the plan you saw: what changed is not listed (for example a file in the way was modified).'],
	])('asks for no new code when the changed plan has nothing left to link (%s)', async (_name, newPlan, text) => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(planChangedAnswer(newPlan), 409),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(text)).toBeInTheDocument()
		expect(within(dialog).queryByText(/Enter a new code/)).not.toBeInTheDocument()
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_B)
		expect(within(dialog).getByText('Everything is in place: there is nothing to link.')).toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Link' })).not.toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('drops the plan when a plan_changed answer carries no usable plan', async () => {
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(planChangedAnswer({ ...planAnswer(PLAN_B), planId: 'NOT-HEX' }), 409),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/show the plan again before linking/)).toBeInTheDocument()
		expect(within(dialog).queryByText(PLAN_A)).not.toBeInTheDocument()
		expect(within(dialog).queryByText('NOT-HEX')).not.toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()

		fireEvent.click(within(dialog).getByRole('button', { name: 'Show the plan again' }))
		await within(dialog).findByTestId('dotfiles-plan-id')
		expect(callsTo(PLAN)).toEqual([{ mode: 'link' }, { mode: 'link' }])
	})

	it('drops the plan and reloads the machine after a timeout', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(errorAnswer('the machine did not answer in time', 'timeout'), 504),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText('Time limit hit; part may be done; check status.')).toBeInTheDocument()
		expect(within(dialog).queryByTestId('dotfiles-plan-id')).not.toBeInTheDocument()
		expect(within(dialog).getByRole('button', { name: 'Show the plan again' })).toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it('shows what a stopped link did before its time ran out, until the plan is shown again', async () => {
		// 504 stopped with the partial result in the link response shape.
		const partial = {
			machine: 'devbox',
			mode: 'link',
			planId: PLAN_A,
			entries: [
				{ src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', op: 'ok' },
				{ src: 'git/.gitconfig', dest: '$HOME/.gitconfig', target: '~/.gitconfig', op: 'linked', backup: '.gitconfig.envmgr-bak-20261209-101500' },
			],
			counts: { changed: 1, ok: 1, skipped: 0, failed: 0 },
		}
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse({ ...errorAnswer('the machine stopped before it finished; part may be done', 'stopped'), result: partial }, 504),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText('Time limit hit; part may be done; check status.')).toBeInTheDocument()
		expect(within(dialog).getByText('Done before the time limit:')).toBeInTheDocument()
		const rows = within(dialog).getAllByRole('row').slice(1)
		expect(rows).toHaveLength(2)
		expect(within(rows[1]).getByText('~/.gitconfig')).toBeInTheDocument()
		expect(within(rows[1]).getByText('Linked')).toBeInTheDocument()
		expect(within(rows[1]).getByText('.gitconfig.envmgr-bak-20261209-101500')).toBeInTheDocument()
		// Part may be done: the plan is dropped and the machine reloaded.
		expect(within(dialog).queryByTestId('dotfiles-plan-id')).not.toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)

		fireEvent.click(within(dialog).getByRole('button', { name: 'Show the plan again' }))
		await within(dialog).findByTestId('dotfiles-plan-id')
		expect(within(dialog).queryByText('Done before the time limit:')).not.toBeInTheDocument()
	})

	it('shows no partial result for a stopped link that carries none', async () => {
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(errorAnswer('the machine stopped before it finished; part may be done', 'stopped'), 504),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText('Time limit hit; part may be done; check status.')).toBeInTheDocument()
		expect(within(dialog).queryByText('Done before the time limit:')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('table')).not.toBeInTheDocument()
	})

	it('drops the plan and reloads the machine when the link got no answer', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => {
				throw new TypeError('Failed to fetch')
			},
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/show the plan again before linking/)).toBeInTheDocument()
		expect(within(dialog).getByText('Failed to fetch')).toBeInTheDocument()
		expect(within(dialog).queryByTestId('dotfiles-plan-id')).not.toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Link' })).not.toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it('drops the plan and reloads the machine after an invalid answer to a link', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(errorAnswer('the machine sent an invalid answer', 'invalid_answer'), 502),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText('The machine sent an invalid answer.')).toBeInTheDocument()
		expect(within(dialog).queryByTestId('dotfiles-plan-id')).not.toBeInTheDocument()
		expect(within(dialog).getByRole('button', { name: 'Show the plan again' })).toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it('keeps the plan and reloads nothing when the link never reached the machine', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(errorAnswer('the machine did not take the job in time; nothing was changed', 'not_delivered'), 504),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText('The machine did not take the job in time; nothing was changed.')).toBeInTheDocument()
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_A)
		expect(within(dialog).queryByText(/show the plan again before linking/)).not.toBeInTheDocument()
		// The code was spent at the hub: a new one links the same plan.
		expect(within(dialog).getByLabelText('TOTP Code')).toHaveValue('')
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('keeps the plan and reloads nothing when the machine was busy', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse(errorAnswer('the machine is busy with a dotfiles change; try again', 'busy'), 409),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '111111' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/The machine is busy with another dotfiles change or other jobs/)).toBeInTheDocument()
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_A)
		expect(within(dialog).getByLabelText('TOTP Code')).toHaveValue('')
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('shows a wrong TOTP code as an error, not a logout, and keeps the plan', async () => {
		const location = stubLocation()
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse({ error: 'invalid TOTP code' }, 401),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '654321' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/Wrong or already used code \(invalid TOTP code\)/)).toBeInTheDocument()
		expect(location.href).toBe('')
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_A)
		expect(within(dialog).getByLabelText('TOTP Code')).toHaveValue('')
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('shows the lockout text on 429', async () => {
		const location = stubLocation()
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse({ error: 'invalid TOTP code' }, 429),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '654321' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/Too many wrong codes/)).toBeInTheDocument()
		expect(location.href).toBe('')
	})

	it('offers no link when everything is in place', async () => {
		const { dialog } = await openPlan({ [PLAN]: () => jsonResponse(inPlacePlan) })

		expect(within(dialog).getByText('Everything is in place: there is nothing to link.')).toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Link' })).not.toBeInTheDocument()
	})

	it('offers no link on a plan without a usable plan id', async () => {
		routeFetch({ [PLAN]: () => jsonResponse({ ...planAnswer(), planId: PLAN_A.slice(0, 12) }) })
		renderTab()
		fireEvent.click(button('Show plan / Link'))
		const dialog = await screen.findByRole('dialog')

		expect(await within(dialog).findByText('The machine sent an invalid answer.')).toBeInTheDocument()
		expect(within(dialog).queryByTestId('dotfiles-plan-id')).not.toBeInTheDocument()
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Link' })).not.toBeInTheDocument()
	})

	it('plans and links in copy mode', async () => {
		const { dialog } = await openPlan({
			[PLAN]: (init) => {
				const { mode } = JSON.parse(init?.body as string) as { mode: string }
				return jsonResponse(mode === 'copy' ? planAnswer(PLAN_COPY, 'copy') : planAnswer())
			},
			[LINK]: () => jsonResponse({ ...linkAnswer, mode: 'copy', planId: PLAN_COPY }),
		})

		const copies = within(dialog).getByRole('button', { name: 'Copies' })
		expect(copies).toHaveAttribute('aria-pressed', 'false')
		fireEvent.click(copies)
		await waitFor(() => {
			expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_COPY)
		})
		expect(within(dialog).getAllByText('Will copy')).toHaveLength(2)

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))
		await within(dialog).findByText(/entries failed/)

		expect(callsTo(PLAN)).toEqual([{ mode: 'link' }, { mode: 'copy' }])
		expect(callsTo(LINK)).toEqual([{ planId: PLAN_COPY, mode: 'copy', totpCode: '123456' }])
	})

	it('clears a typed code when the mode is switched', async () => {
		const { dialog } = await openPlan({
			[PLAN]: (init) => {
				const { mode } = JSON.parse(init?.body as string) as { mode: string }
				return jsonResponse(mode === 'copy' ? planAnswer(PLAN_COPY, 'copy') : planAnswer())
			},
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		expect(within(dialog).getByRole('button', { name: 'Link' })).toBeEnabled()
		fireEvent.click(within(dialog).getByRole('button', { name: 'Copies' }))
		await waitFor(() => {
			expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_COPY)
		})

		// The code was typed for the other plan: it is gone, and so is Link.
		expect(within(dialog).getByLabelText('TOTP Code')).toHaveValue('')
		expect(within(dialog).getByRole('button', { name: 'Link' })).toBeDisabled()
		expect(callsTo(LINK)).toEqual([])
	})

	it('clears a typed code when the dialog is closed', async () => {
		const { dialog } = await openPlan({ [PLAN]: () => jsonResponse(planAnswer()) })

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())

		// The same plan again: the code typed for the closed dialog is gone.
		fireEvent.click(button('Show plan / Link'))
		const again = await screen.findByRole('dialog')
		await within(again).findByTestId('dotfiles-plan-id')
		expect(within(again).getByLabelText('TOTP Code')).toHaveValue('')
		expect(within(again).getByRole('button', { name: 'Link' })).toBeDisabled()
		expect(callsTo(LINK)).toEqual([])
	})

	it('never shows a plan that was asked for before the dialog was closed and opened again', async () => {
		let answerFirst: (r: Response) => void = () => {}
		let calls = 0
		routeFetch({
			[PLAN]: () => {
				calls += 1
				// The first plan stays in flight until released.
				return calls === 1 ? new Promise<Response>((resolve) => { answerFirst = resolve }) : jsonResponse(planAnswer(PLAN_B))
			},
		})
		renderTab()

		fireEvent.click(button('Show plan / Link'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Close' }))
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())

		fireEvent.click(button('Show plan / Link'))
		const dialog = await screen.findByRole('dialog')
		await waitFor(() => expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_B))

		answerFirst(jsonResponse(planAnswer(PLAN_A)))
		await new Promise((resolve) => setTimeout(resolve, 0))
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_B)
		expect(callsTo(PLAN)).toHaveLength(2)
	})

	it('shows the copy hint for a Windows machine only', async () => {
		routeFetch({ [PLAN]: () => jsonResponse(planAnswer()) })
		renderTab({ inventory: windowsInventory() })
		fireEvent.click(button('Show plan / Link'))
		const dialog = await screen.findByRole('dialog')
		await within(dialog).findByTestId('dotfiles-plan-id')
		expect(within(dialog).getByText(/Windows makes symbolic links only with Developer Mode/)).toBeInTheDocument()
	})

	it('shows no copy hint on Linux until a symlink is refused', async () => {
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse({
				...linkAnswer,
				entries: [{ src: 'git/.gitconfig', dest: '$HOME/.gitconfig', target: '~/.gitconfig', op: 'failed', reason: 'symlink_not_permitted', failed: true }],
				counts: { changed: 0, ok: 0, skipped: 0, failed: 1 },
			}),
		})
		expect(within(dialog).queryByText(/Windows makes symbolic links only with Developer Mode/)).not.toBeInTheDocument()

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText(/Windows makes symbolic links only with Developer Mode/)).toBeInTheDocument()
	})

	it('holds no input but the TOTP code and the mode switch', async () => {
		const { dialog } = await openPlan({ [PLAN]: () => jsonResponse(planAnswer()) })

		expect(inputsIn(dialog)).toEqual([within(dialog).getByLabelText('TOTP Code')])
		expect(within(dialog).getAllByRole('textbox')).toHaveLength(1)
		expect(within(dialog).queryByRole('combobox')).not.toBeInTheDocument()
		expect(within(dialog).getByRole('button', { name: 'Symbolic links' })).toHaveAttribute('aria-pressed', 'true')
	})

	it('keeps the dialog open while a link runs', async () => {
		const { dialog } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => pending(),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Close' })).toBeDisabled())
		fireEvent.keyDown(dialog, { key: 'Escape' })
		expect(screen.getByRole('dialog')).toBeInTheDocument()
	})
})

describe('DotfilesTab unlink', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('runs the dry run first, has no TOTP field, says how to remove copies, then unlinks', async () => {
		routeFetch({
			[UNLINK]: (init) => {
				const { dryRun } = JSON.parse(init?.body as string) as { dryRun: boolean }
				return jsonResponse(dryRun ? unlinkPreview : unlinkAnswer)
			},
		})
		const { onChanged } = renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')

		expect(await within(dialog).findByText('Will remove')).toBeInTheDocument()
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }])
		expect(within(dialog).getByText(/This is a dry run: nothing has changed yet/)).toBeInTheDocument()
		expect(within(dialog).getByText('3 destinations recorded.')).toBeInTheDocument()
		expect(within(dialog).getByText('Will remove and put the backup back')).toBeInTheDocument()
		expect(within(dialog).getByText('Will keep')).toBeInTheDocument()
		expect(within(dialog).getByText('A copy is kept: it may have been edited.')).toBeInTheDocument()
		expect(within(dialog).getByText(/remove copies on that machine with `envmgr dotfiles unlink --force`/)).toBeInTheDocument()
		expect(inputsIn(dialog)).toEqual([])
		expect(within(dialog).queryByLabelText('TOTP Code')).not.toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()

		fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink' }))

		expect(await within(dialog).findByText('Removed; backup put back')).toBeInTheDocument()
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }, { dryRun: false }])
		expect(within(dialog).getByText('Done: 2 removed, 1 backups put back, 1 kept, 0 already gone.')).toBeInTheDocument()
		expect(within(dialog).getByText(/`envmgr dotfiles unlink --force`/)).toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
	})

	it('offers no unlink when the dry run finds nothing to do', async () => {
		routeFetch({ [UNLINK]: () => jsonResponse(unlinkNothing) })
		renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')

		expect(await within(dialog).findByText(/Nothing to unlink/)).toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument()
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }])
	})

	it('never turns a preview that is not a dry run into a second unlink', async () => {
		routeFetch({ [UNLINK]: () => jsonResponse({ ...unlinkPreview, dryRun: false }) })
		renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')

		await within(dialog).findByText('3 destinations recorded.')
		expect(within(dialog).queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument()
		expect(within(dialog).getByText('The machine sent an invalid answer.')).toBeInTheDocument()
		expect(within(dialog).queryByText(/This is a dry run/)).not.toBeInTheDocument()
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }])
	})

	it('never reads a preview without the dryRun flag as a dry run', async () => {
		routeFetch({ [UNLINK]: () => jsonResponse(unlinkPreviewWithoutFlag) })
		renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')

		await within(dialog).findByText('3 destinations recorded.')
		expect(within(dialog).queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument()
		expect(within(dialog).getByText('The machine sent an invalid answer.')).toBeInTheDocument()
		expect(within(dialog).queryByText(/This is a dry run/)).not.toBeInTheDocument()
		expect(within(dialog).queryByText(/Nothing to unlink/)).not.toBeInTheDocument()
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }])
	})

	// unlinkRoutes answers the dry run with unlinkPreview and the real unlink
	// with real().
	function unlinkRoutes(real: () => Response | Promise<Response>) {
		routeFetch({
			[UNLINK]: (init) => {
				const { dryRun } = JSON.parse(init?.body as string) as { dryRun: boolean }
				return dryRun ? jsonResponse(unlinkPreview) : real()
			},
		})
	}

	it.each([
		['a timeout', () => jsonResponse(errorAnswer('the machine did not answer in time', 'timeout'), 504), 'Time limit hit; part may be done; check status.'],
		['a stop', () => jsonResponse(errorAnswer('stopped', 'stopped'), 504), 'Time limit hit; part may be done; check status.'],
		['an invalid answer', () => jsonResponse(errorAnswer('invalid', 'invalid_answer'), 502), 'The machine sent an invalid answer.'],
		['a 500', () => jsonResponse({ error: 'internal error' }, 500), 'internal error'],
		['no answer', () => {
			throw new TypeError('Failed to fetch')
		}, 'Failed to fetch'],
	])('drops the dry run after %s to a real unlink and runs it again before another', async (_name, real, text) => {
		unlinkRoutes(real)
		const { onChanged } = renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')
		await within(dialog).findByText('Will remove')
		fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink' }))

		expect(await within(dialog).findByText(text)).toBeInTheDocument()
		expect(within(dialog).getByText('The unlink may have run in part: run the dry run again before unlinking.')).toBeInTheDocument()
		expect(within(dialog).queryByText('Will remove')).not.toBeInTheDocument()
		expect(within(dialog).queryByText(/This is a dry run/)).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }, { dryRun: false }])

		fireEvent.click(within(dialog).getByRole('button', { name: 'Show the dry run again' }))

		expect(await within(dialog).findByText('Will remove')).toBeInTheDocument()
		expect(within(dialog).queryByText(/The unlink may have run in part/)).not.toBeInTheDocument()
		expect(within(dialog).queryByText(text)).not.toBeInTheDocument()
		expect(within(dialog).getByRole('button', { name: 'Unlink' })).toBeEnabled()
		expect(callsTo(UNLINK)).toEqual([{ dryRun: true }, { dryRun: false }, { dryRun: true }])
	})

	it('shows what a stopped unlink did before its time ran out, until the dry run runs again', async () => {
		// 504 stopped with the partial result in the unlink response shape.
		const partial = {
			machine: 'devbox',
			dryRun: false,
			recorded: 3,
			entries: [{ src: 'bash/.bashrc', target: '~/.bashrc', op: 'unlinked' }],
			counts: { unlinked: 1, restored: 0, kept: 0, gone: 0, failed: 0 },
		}
		unlinkRoutes(() => jsonResponse({ ...errorAnswer('the machine stopped before it finished; part may be done', 'stopped'), result: partial }, 504))
		const { onChanged } = renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')
		await within(dialog).findByText('Will remove')
		fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink' }))

		expect(await within(dialog).findByText('Time limit hit; part may be done; check status.')).toBeInTheDocument()
		expect(within(dialog).getByText('Done before the time limit:')).toBeInTheDocument()
		const rows = within(dialog).getAllByRole('row').slice(1)
		expect(rows).toHaveLength(1)
		expect(within(rows[0]).getByText('~/.bashrc')).toBeInTheDocument()
		expect(within(rows[0]).getByText('Removed')).toBeInTheDocument()
		expect(within(dialog).getByText('The unlink may have run in part: run the dry run again before unlinking.')).toBeInTheDocument()
		expect(onChanged).toHaveBeenCalledTimes(1)

		fireEvent.click(within(dialog).getByRole('button', { name: 'Show the dry run again' }))
		expect(await within(dialog).findByText('Will remove')).toBeInTheDocument()
		expect(within(dialog).queryByText('Done before the time limit:')).not.toBeInTheDocument()
	})

	it.each([
		['refused (busy)', () => jsonResponse(errorAnswer('the machine is busy with a dotfiles change; try again', 'busy'), 409), 'The machine is busy with another dotfiles change or other jobs; try again.'],
		['never delivered', () => jsonResponse(errorAnswer('the machine did not take the job in time; nothing was changed', 'not_delivered'), 504), 'The machine did not take the job in time; nothing was changed.'],
	])('keeps the dry run and reloads nothing after an unlink %s: nothing ran', async (_name, real, text) => {
		unlinkRoutes(real)
		const { onChanged } = renderTab()

		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')
		await within(dialog).findByText('Will remove')
		fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink' }))

		expect(await within(dialog).findByText(text)).toBeInTheDocument()
		expect(within(dialog).getByText('Will remove')).toBeInTheDocument()
		expect(within(dialog).queryByText(/The unlink may have run in part/)).not.toBeInTheDocument()
		expect(within(dialog).getByRole('button', { name: 'Unlink' })).toBeEnabled()
		expect(onChanged).not.toHaveBeenCalled()
	})
})

describe('DotfilesTab errors', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('never shows the text of an answer whose code it does not know', async () => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer('child says: /home/alice/.ssh/id_ed25519 is unreadable', 'request_error'), 400) })
		renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findByText('The request failed (request_error).')).toBeInTheDocument()
		expect(screen.queryByText(/alice/)).not.toBeInTheDocument()
	})

	it('shows the hub text of a refusal without a code', async () => {
		routeFetch({ [STATUS]: () => jsonResponse({ error: 'missing or wrong scope for this route' }, 403) })
		renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findByText('missing or wrong scope for this route')).toBeInTheDocument()
	})

	// The hub answers a failure whose code it does not know (or that has
	// none) with code failed (502) and its own generic text.
	it('shows its own text for a failure the hub calls failed, and reloads the machine', async () => {
		routeFetch({
			[STATUS]: () => jsonResponse(statusAnswer),
			[PULL]: () => jsonResponse(errorAnswer('the dotfiles operation failed on the machine; see the agent log there', 'failed'), 502),
		})
		const { onChanged } = renderTab()
		fireEvent.click(button('Check status'))
		await screen.findByText('3 entries: 1 in place, 2 not in place')

		fireEvent.click(button('Pull'))
		fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Pull' }))

		expect(await screen.findByText('The dotfiles operation failed on the machine; see the agent log on that machine.')).toBeInTheDocument()
		expect(screen.queryByText('The request failed (failed).')).not.toBeInTheDocument()
		// Its effect is unknown: the machine may have changed.
		expect(onChanged).toHaveBeenCalledTimes(1)
		expect(screen.getByText(/Something changed on the machine since this status/)).toBeInTheDocument()
	})

	// The hub's own refusals of a malformed request carry no code: their text
	// is the hub's, they change nothing, and they keep what the dialog shows.
	it('shows a link refused for its plan id by the hub text and keeps the plan', async () => {
		const { dialog, onChanged } = await openPlan({
			[PLAN]: () => jsonResponse(planAnswer()),
			[LINK]: () => jsonResponse({ error: 'invalid plan id' }, 400),
		})

		fireEvent.change(within(dialog).getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(within(dialog).getByRole('button', { name: 'Link' }))

		expect(await within(dialog).findByText('invalid plan id')).toBeInTheDocument()
		expect(within(dialog).getByTestId('dotfiles-plan-id')).toHaveTextContent(PLAN_A)
		expect(within(dialog).queryByText(/show the plan again before linking/)).not.toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('shows a plan refused for its mode by the hub text', async () => {
		routeFetch({ [PLAN]: () => jsonResponse({ error: 'invalid mode (link or copy)' }, 400) })
		const { onChanged } = renderTab()

		fireEvent.click(button('Show plan / Link'))
		const dialog = await screen.findByRole('dialog')

		expect(await within(dialog).findByText('invalid mode (link or copy)')).toBeInTheDocument()
		expect(within(dialog).queryByTestId('dotfiles-plan-id')).not.toBeInTheDocument()
		expect(within(dialog).queryByRole('button', { name: 'Link' })).not.toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('shows an unlink refused for a missing dryRun by the hub text and keeps the dry run', async () => {
		routeFetch({
			[UNLINK]: (init) => {
				const { dryRun } = JSON.parse(init?.body as string) as { dryRun: boolean }
				return dryRun ? jsonResponse(unlinkPreview) : jsonResponse({ error: 'dryRun is required' }, 400)
			},
		})
		const { onChanged } = renderTab()
		fireEvent.click(button('Unlink'))
		const dialog = screen.getByRole('dialog')
		await within(dialog).findByText('Will remove')

		fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink' }))

		expect(await within(dialog).findByText('dryRun is required')).toBeInTheDocument()
		expect(within(dialog).getByText('Will remove')).toBeInTheDocument()
		expect(within(dialog).getByRole('button', { name: 'Unlink' })).toBeEnabled()
		expect(within(dialog).queryByText(/may have run in part/)).not.toBeInTheDocument()
		expect(onChanged).not.toHaveBeenCalled()
	})

	it('reloads the machine when the hub says the grant is gone', async () => {
		routeFetch({ [STATUS]: () => jsonResponse(errorAnswer('dotfiles control was not granted', 'not_granted'), 403) })
		const { onChanged } = renderTab()

		fireEvent.click(button('Check status'))

		expect(await screen.findAllByText(/Dotfiles control is off for this machine/)).not.toHaveLength(0)
		expect(onChanged).toHaveBeenCalledTimes(1)
		expect(button('Check status')).toBeEnabled()
		expect(screen.queryByRole('button', { name: 'Pull' })).not.toBeInTheDocument()
	})
})
