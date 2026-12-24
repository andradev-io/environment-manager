import { describe, it, expect } from 'vitest'
import { dotfilesTabView, failureInBanner, nextLastCode } from './tabView'
import type { DotfilesTabInput } from './tabView'

const ready: DotfilesTabInput = {
	online: true,
	role: 'rw',
	granted: true,
	version: '1.0.0-beta.12',
	registered: true,
	lastCode: null,
}

describe('dotfilesTabView', () => {
	it('offers every action on a ready machine, with no banner', () => {
		expect(dotfilesTabView(ready)).toMatchObject({ banner: null, actions: 'all' })
	})

	it('offers nothing without the grant: the allow hint, or update for an older envmgr', () => {
		expect(dotfilesTabView({ ...ready, granted: false })).toMatchObject({ banner: 'notGranted', actions: 'none' })
		expect(dotfilesTabView({ ...ready, granted: false, version: '1.0.0-beta.10' })).toMatchObject({ banner: 'update', actions: 'none' })
		expect(dotfilesTabView({ ...ready, granted: false, version: 'dev' })).toMatchObject({ banner: 'notGranted', versionSupport: 'supported' })
		expect(dotfilesTabView({ ...ready, granted: false, version: undefined })).toMatchObject({ banner: 'notGranted', versionSupport: 'unknown' })
		// Even offline, read-only or busy: no grant, no action.
		expect(dotfilesTabView({ ...ready, granted: false, online: false, role: 'ro', lastCode: 'busy' })).toMatchObject({ actions: 'none' })
	})

	it('does not lock a granted machine on a stale inventory version', () => {
		expect(dotfilesTabView({ ...ready, version: '1.0.0-beta.10' })).toMatchObject({ banner: null, actions: 'all' })
	})

	it('disables the actions while the machine is offline', () => {
		expect(dotfilesTabView({ ...ready, online: false })).toMatchObject({ banner: 'offline', actions: 'disabled' })
		expect(dotfilesTabView({ ...ready, online: false, lastCode: 'privileged' })).toMatchObject({ banner: 'offline', actions: 'disabled' })
	})

	it('keeps only Check status after a lasting refusal', () => {
		const cases: [string, string][] = [
			['privileged', 'privileged'],
			['no_repository', 'noRepository'],
			['repo_refused', 'repoRefused'],
			['read_only', 'readOnly'],
			['unknown_operation', 'update'],
			['not_granted', 'notGranted'],
			['not_implemented', 'parentOld'],
		]
		for (const [code, banner] of cases) {
			expect(dotfilesTabView({ ...ready, lastCode: code }), code).toMatchObject({ banner, actions: 'statusOnly' })
		}
	})

	it('keeps only Check status on a read-only machine or any role but rw', () => {
		expect(dotfilesTabView({ ...ready, role: 'ro' })).toMatchObject({ banner: 'readOnly', actions: 'statusOnly' })
		expect(dotfilesTabView({ ...ready, role: '' })).toMatchObject({ banner: 'readOnly', actions: 'statusOnly' })
		expect(dotfilesTabView({ ...ready, role: 'admin' })).toMatchObject({ banner: 'readOnly', actions: 'statusOnly' })
	})

	it('keeps only Check status without a registered repository', () => {
		expect(dotfilesTabView({ ...ready, registered: false })).toMatchObject({ banner: 'noRepository', actions: 'statusOnly' })
		expect(dotfilesTabView({ ...ready, registered: undefined })).toMatchObject({ banner: null, actions: 'all' })
	})

	it('says try again while busy or locked, and keeps the actions', () => {
		expect(dotfilesTabView({ ...ready, lastCode: 'busy' })).toMatchObject({ banner: 'busy', actions: 'all' })
		expect(dotfilesTabView({ ...ready, lastCode: 'locked' })).toMatchObject({ banner: 'busy', actions: 'all' })
	})

	it('ignores codes that say nothing lasting about the machine', () => {
		for (const code of ['repo_dirty', 'plan_changed', 'git_failed', 'toString', '__proto__', 'constructor']) {
			expect(dotfilesTabView({ ...ready, lastCode: code }), code).toMatchObject({ banner: null, actions: 'all' })
		}
	})
})

describe('failureInBanner', () => {
	it('is true only when the banner shown says what the failure says', () => {
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: 'busy' }), 'busy')).toBe(true)
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: 'locked' }), 'locked')).toBe(true)
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: 'privileged' }), 'privileged')).toBe(true)
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: 'not_implemented' }), 'not_implemented')).toBe(true)
		expect(failureInBanner(dotfilesTabView({ ...ready, role: 'ro' }), 'read_only')).toBe(true)
		expect(failureInBanner(dotfilesTabView({ ...ready, online: false, lastCode: 'offline' }), 'offline')).toBe(true)
	})

	it('is false when the banner says something else or nothing', () => {
		// A lasting refusal stays in the banner: a later busy is its own news.
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: 'privileged' }), 'busy')).toBe(false)
		// Online again: no offline banner, so the failure says it.
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: 'offline' }), 'offline')).toBe(false)
		expect(failureInBanner(dotfilesTabView(ready), 'repo_dirty')).toBe(false)
		expect(failureInBanner(dotfilesTabView(ready), 'busy')).toBe(false)
		expect(failureInBanner(dotfilesTabView(ready), null)).toBe(false)
		expect(failureInBanner(dotfilesTabView({ ...ready, lastCode: '__proto__' }), '__proto__')).toBe(false)
	})
})

describe('nextLastCode', () => {
	const lasting = ['not_granted', 'unknown_operation', 'privileged', 'no_repository', 'repo_refused', 'read_only', 'not_implemented']

	it('forgets every code after a success', () => {
		for (const prev of [null, 'busy', ...lasting]) {
			expect(nextLastCode(prev, { ok: true }), String(prev)).toBeNull()
		}
	})

	it('keeps a lasting refusal through failures that say nothing about it', () => {
		for (const prev of lasting) {
			for (const code of ['busy', 'locked', 'offline', 'timeout', 'stopped', 'not_delivered', 'git_failed', 'plan_changed', '__proto__', null]) {
				expect(nextLastCode(prev, { ok: false, code }), `${prev} then ${String(code)}`).toBe(prev)
			}
		}
	})

	it('takes a newer lasting refusal, and any code after a passing one', () => {
		expect(nextLastCode('privileged', { ok: false, code: 'repo_refused' })).toBe('repo_refused')
		expect(nextLastCode('not_granted', { ok: false, code: 'unknown_operation' })).toBe('unknown_operation')
		expect(nextLastCode(null, { ok: false, code: 'busy' })).toBe('busy')
		expect(nextLastCode('busy', { ok: false, code: 'offline' })).toBe('offline')
		expect(nextLastCode('busy', { ok: false, code: null })).toBeNull()
		expect(nextLastCode('locked', { ok: false, code: 'privileged' })).toBe('privileged')
	})
})
