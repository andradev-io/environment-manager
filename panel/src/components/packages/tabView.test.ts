import { describe, it, expect } from 'vitest'
import { canCancel, lastCodeAfter, packagesTabView } from './tabView'
import type { PackagesTabInput } from './tabView'
import type { PackagesAnswerFrom } from '../../hooks/usePhaseF'

const ready: PackagesTabInput = {
	online: true,
	role: 'rw',
	granted: true,
	version: '1.0.0-beta.13',
	lastCode: null,
	openRequest: false,
	heldCount: 0,
	listLoaded: true,
}

// Everything that can show a banner at once: each step below removes the
// cause of the banner before it, so the next one in section 9's order wins.
const everything: PackagesTabInput = {
	online: false,
	role: 'ro',
	granted: false,
	version: '1.0.0-beta.13',
	lastCode: 'privileged',
	openRequest: true,
	heldCount: 2,
	listLoaded: true,
}

describe('packagesTabView', () => {
	it('offers a new request and sending on a ready machine, with no banner', () => {
		expect(packagesTabView(ready)).toEqual({ banner: null, canRequest: true, canSend: true, versionSupport: 'supported' })
	})

	it('shows the banners in order, first match wins: offline, not granted, update, read-only, privileged, open, held', () => {
		const steps: [Partial<PackagesTabInput>, string | null][] = [
			[{}, 'offline'],
			[{ online: true }, 'notGranted'],
			[{ online: true, version: '1.0.0-beta.12' }, 'update'],
			[{ online: true, granted: true }, 'readOnly'],
			[{ online: true, granted: true, role: 'rw' }, 'privileged'],
			[{ online: true, granted: true, role: 'rw', lastCode: null }, 'requestOpen'],
			[{ online: true, granted: true, role: 'rw', lastCode: null, openRequest: false }, 'held'],
			[{ online: true, granted: true, role: 'rw', lastCode: null, openRequest: false, heldCount: 0 }, null],
		]
		for (const [change, banner] of steps) {
			expect(packagesTabView({ ...everything, ...change }).banner, JSON.stringify(change)).toBe(banner)
		}
	})

	it('lets the version decide between the allow command and the update text without the grant', () => {
		const off = { ...ready, granted: false }
		expect(packagesTabView({ ...off, version: '1.0.0-beta.12' })).toMatchObject({ banner: 'update', versionSupport: 'too_old' })
		expect(packagesTabView({ ...off, version: '1.0.0-beta.13' })).toMatchObject({ banner: 'notGranted', versionSupport: 'supported' })
		expect(packagesTabView({ ...off, version: '1.0.0' })).toMatchObject({ banner: 'notGranted' })
		expect(packagesTabView({ ...off, version: 'dev' })).toMatchObject({ banner: 'notGranted', versionSupport: 'supported' })
		expect(packagesTabView({ ...off, version: undefined })).toMatchObject({ banner: 'notGranted', versionSupport: 'unknown' })
		expect(packagesTabView({ ...off, version: 'garbage' })).toMatchObject({ banner: 'notGranted', versionSupport: 'unknown' })
	})

	it('shows update for an older envmgr with the grant, and after an unknown_operation answer', () => {
		expect(packagesTabView({ ...ready, version: '1.0.0-beta.10' })).toMatchObject({ banner: 'update', canRequest: false })
		expect(packagesTabView({ ...ready, lastCode: 'unknown_operation' })).toMatchObject({ banner: 'update' })
	})

	it('reads any role but rw as read-only, and a read_only answer too', () => {
		for (const role of ['ro', '', 'admin', 'RW']) {
			expect(packagesTabView({ ...ready, role }), role).toMatchObject({ banner: 'readOnly', canRequest: false, canSend: false })
		}
		expect(packagesTabView({ ...ready, lastCode: 'read_only' })).toMatchObject({ banner: 'readOnly' })
		expect(packagesTabView({ ...ready, lastCode: 'not_granted' })).toMatchObject({ banner: 'notGranted' })
	})

	it('offers nothing new while the machine record blocks it or a request is open', () => {
		const blocked: Partial<PackagesTabInput>[] = [
			{ online: false },
			{ granted: false },
			{ version: '1.0.0-beta.12' },
			{ role: 'ro' },
			{ openRequest: true },
			{ listLoaded: false },
		]
		for (const change of blocked) {
			expect(packagesTabView({ ...ready, ...change }), JSON.stringify(change)).toMatchObject({ canRequest: false, canSend: false })
		}
	})

	it('keeps the form reachable after a refusal the machine answered, so it can ask again', () => {
		for (const lastCode of ['privileged', 'unknown_operation', 'read_only', 'not_granted']) {
			expect(packagesTabView({ ...ready, lastCode }), lastCode).toMatchObject({ canRequest: true })
		}
	})

	it('offers both a new request and sending while held requests wait', () => {
		expect(packagesTabView({ ...ready, heldCount: 3 })).toMatchObject({ banner: 'held', canRequest: true, canSend: true })
	})
})

describe('lastCodeAfter', () => {
	it('clears a refusal banner only after an accepted call that disproves it', () => {
		// Each lasting code, and the calls whose acceptance clears it.
		const clearedBy: Record<string, PackagesAnswerFrom[]> = {
			// options and requests need the grant; a cancel does not.
			not_granted: ['options', 'request'],
			// any packages call the machine takes proves it knows them.
			unknown_operation: ['options', 'request', 'cancel'],
			// options and requests are refused to a privileged agent; a cancel is not.
			privileged: ['options', 'request'],
			// only a request needs the read-write role.
			read_only: ['request'],
		}
		const all: PackagesAnswerFrom[] = ['options', 'request', 'cancel', 'hub']
		for (const [code, clearing] of Object.entries(clearedBy)) {
			for (const from of all) {
				expect(lastCodeAfter(code, from), `${code} after ${from}`).toBe(clearing.includes(from) ? null : code)
			}
		}
		for (const from of all) {
			expect(lastCodeAfter(null, from), from).toBeNull()
		}
	})
})

describe('canCancel', () => {
	it('cancels a held draft always, and a request the machine has only while online and before it runs', () => {
		expect(canCancel('held', false)).toBe(true)
		for (const state of ['requested', 'planning', 'awaiting_approval']) {
			expect(canCancel(state, true), state).toBe(true)
			expect(canCancel(state, false), state).toBe(false)
		}
		for (const state of ['running', 'finished', 'failed', 'rejected', 'expired', 'cancelled', 'plan_changed', 'other']) {
			expect(canCancel(state, true), state).toBe(false)
		}
	})
})
