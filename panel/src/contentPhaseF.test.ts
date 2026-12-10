import { describe, it, expect } from 'vitest'
import {
	contentPhaseF,
	failureText,
	needsPersonText,
	outcomeText,
	planStatusText,
	requestMessage,
	requesterText,
	selectionText,
	stateLabel,
} from './contentPhaseF'
import { content } from './content'
import {
	PACKAGES_ERROR_CODES,
	PACKAGES_OUTCOMES,
	PACKAGES_PLAN_STATUSES,
	PACKAGES_REASONS,
	PACKAGES_STATES,
} from './api/phaseF'
import type { PackagesFailure } from './api/phaseF'

const MACHINE_TEXT = 'C:\\Users\\someone\\secret.yaml choco install --force'

function failure(over: Partial<PackagesFailure>): PackagesFailure {
	return { status: 409, code: null, message: MACHINE_TEXT, name: null, ...over }
}

describe('contentPhaseF texts', () => {
	it('has a fixed text for every code, reason, state, plan status and outcome', () => {
		for (const code of PACKAGES_ERROR_CODES) {
			expect(contentPhaseF.codes[code], code).toMatch(/\.$/)
		}
		for (const reason of PACKAGES_REASONS) {
			expect(contentPhaseF.reasons[reason], reason).toMatch(/\.$/)
		}
		for (const state of PACKAGES_STATES) {
			expect(contentPhaseF.states[state], state).toMatch(/\.$/)
			expect(stateLabel(state), state).not.toBe(state)
		}
		for (const status of PACKAGES_PLAN_STATUSES) {
			expect(planStatusText(status), status).not.toBe(status)
		}
		for (const outcome of PACKAGES_OUTCOMES) {
			expect(outcomeText(outcome), outcome).not.toBe(outcome)
		}
	})

	it('names the way out of a needs_person item, an elevated terminal for choco', () => {
		expect(needsPersonText('choco')).toBe(contentPhaseF.needsPerson.choco)
		expect(contentPhaseF.needsPerson.choco).toContain('elevated terminal')
		expect(contentPhaseF.needsPerson.choco).toContain('envmgr packages install')
		for (const manager of ['winget', 'apt', '', 'Choco']) {
			expect(needsPersonText(manager), manager).toBe(contentPhaseF.needsPerson.other)
		}
	})

	it('shows the reason of a final request first, and the state otherwise', () => {
		expect(requestMessage('failed', 'install_failed')).toBe(contentPhaseF.reasons.install_failed)
		expect(requestMessage('cancelled', 'by_parent')).toBe('Cancelled from the panel.')
		expect(requestMessage('awaiting_approval', '')).toBe(contentPhaseF.states.awaiting_approval)
		expect(requestMessage('failed', 'some_new_reason')).toBe(contentPhaseF.states.failed)
		expect(requestMessage('failed', null)).toBe(contentPhaseF.states.failed)
	})

	it('shows a state it does not know as the identifier it is, and anything else not at all', () => {
		expect(stateLabel('paused')).toBe('paused')
		expect(requestMessage('paused', '')).toBe('paused')
		expect(stateLabel(MACHINE_TEXT)).toBe(contentPhaseF.unknownState)
		expect(requestMessage(MACHINE_TEXT, MACHINE_TEXT)).toBe(contentPhaseF.unknownState)
		expect(planStatusText('<b>x</b>')).toBe(contentPhaseF.unknownState)
		// Names on every object's prototype are not texts.
		expect(outcomeText('constructor')).toBe('constructor')
		expect(stateLabel('toString')).toBe(contentPhaseF.unknownState)
	})

	it('shows who asked: the admin or an API token, nothing else', () => {
		expect(requesterText('admin')).toBe('the admin (panel)')
		expect(requesterText('token:ci-deploy.1')).toBe('API token ci-deploy.1')
		for (const other of ['token:', 'token:-x', 'token:a b', 'root', 'Admin', `token:${'a'.repeat(65)}`, 7, null, undefined]) {
			expect(requesterText(other), String(other)).toBe('—')
		}
	})

	it('shows what a request asks for', () => {
		expect(selectionText({ kind: 'groups', names: ['base', 'dev'] })).toBe('Groups: base, dev')
		expect(selectionText({ kind: 'names', names: ['git'] })).toBe('Packages: git')
		expect(selectionText(null)).toBe('—')
	})
})

describe('contentPhaseF failureText', () => {
	it('shows the fixed text of every code, never the message that came with it', () => {
		for (const code of PACKAGES_ERROR_CODES) {
			for (const status of [409, 504, 404, 503, 400]) {
				const text = failureText(failure({ status, code }))
				expect(text, code).toBe(contentPhaseF.codes[code])
				expect(text, code).not.toContain(MACHINE_TEXT)
			}
		}
	})

	it('keeps the texts of the codes the tab must explain', () => {
		expect(failureText(failure({ code: 'drafts_full' }))).toBe('This machine already has 5 held requests; send or cancel one first.')
		expect(failureText(failure({ code: 'planner_busy' }))).toBe('The machine is still finishing an earlier plan; try again in a moment.')
		expect(failureText(failure({ status: 504, code: 'not_delivered' }))).toBe('The machine did not take the request in time; nothing was stored there.')
		expect(failureText(failure({ status: 504, code: 'timeout' }))).toBe('The machine did not answer in time; the request may have reached it, and its state shows here when it reports.')
	})

	it('says what a timeout may have done, per call, as the hub does', () => {
		const timeout = failure({ status: 504, code: 'timeout' })
		expect(failureText(timeout, 'request')).toBe('The machine did not answer in time; the request may have reached it, and its state shows here when it reports.')
		expect(failureText(timeout, 'cancel')).toBe('The machine did not answer in time; the request may have been cancelled there, and its state shows here when it reports.')
		expect(failureText(timeout, 'options')).toBe('The machine did not answer in time.')
	})

	it('names both causes of busy: a dotfiles job or a full job queue', () => {
		expect(failureText(failure({ status: 409, code: 'busy' }))).toBe('The machine is busy with a dotfiles change or other jobs; try again in a moment.')
	})

	it('explains the 503 the hub answers when it cannot check a request, never its message', () => {
		expect(PACKAGES_ERROR_CODES).toContain('hub_unavailable')
		const text = failureText(failure({ status: 503, code: 'hub_unavailable' }))
		expect(text).toBe('The parent cannot check this request right now; try again later.')
		expect(text).not.toContain(MACHINE_TEXT)
	})

	it('names the package the catalog lacks when the hub named one', () => {
		expect(failureText(failure({ code: 'unknown_package', name: 'ripgrep' }))).toBe("The machine's built-in catalog has no package named ripgrep.")
		expect(failureText(failure({ code: 'unknown_package' }))).toBe(contentPhaseF.codes.unknown_package)
	})

	it('shows the TOTP wording for a failed re-check, and the lockout while locked out', () => {
		expect(failureText(failure({ status: 401, message: 'invalid TOTP code' }))).toBe(content.totp.invalid)
		expect(failureText(failure({ status: 429, message: 'invalid TOTP code' }))).toBe(content.totp.lockedOut)
	})

	it('never shows the message of a code it does not know', () => {
		expect(failureText(failure({ code: 'disk_full' }))).toBe('The request failed (disk_full).')
		expect(failureText(failure({ status: 502, code: MACHINE_TEXT }))).toBe('The request failed (HTTP 502).')
		expect(failureText(failure({ code: 'constructor' }))).toBe('The request failed (constructor).')
		expect(failureText(failure({ code: 'hasOwnProperty' }))).toBe('The request failed (HTTP 409).')
	})

	it('shows its own line when no answer came, and the hub refusal of a request without a code', () => {
		expect(failureText(failure({ status: 0, message: 'Failed to fetch' }))).toBe(contentPhaseF.noAnswer)
		expect(failureText(failure({ status: 409, message: 'idempotency key reused with a different request' }))).toBe('idempotency key reused with a different request')
		expect(failureText(failure({ status: 500, message: '' }))).toBe('The request failed (HTTP 500).')
	})
})
