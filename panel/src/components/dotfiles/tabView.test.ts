import { describe, it, expect } from 'vitest'
import { dotfilesTabView } from './tabView'
import type { DotfilesTabInput } from './tabView'

const ready: DotfilesTabInput = {
	online: true,
	role: 'rw',
	granted: true,
	version: '1.0.0-beta.6',
	registered: true,
	lastCode: null,
}

describe('dotfilesTabView', () => {
	it('offers every action on a ready machine, with no banner', () => {
		expect(dotfilesTabView(ready)).toMatchObject({ banner: null, actions: 'all' })
	})

	it('offers nothing without the grant: the allow hint, or update for an older envmgr', () => {
		expect(dotfilesTabView({ ...ready, granted: false })).toMatchObject({ banner: 'notGranted', actions: 'none' })
		expect(dotfilesTabView({ ...ready, granted: false, version: '1.0.0-beta.5' })).toMatchObject({ banner: 'update', actions: 'none' })
		expect(dotfilesTabView({ ...ready, granted: false, version: 'dev' })).toMatchObject({ banner: 'notGranted', versionSupport: 'supported' })
		expect(dotfilesTabView({ ...ready, granted: false, version: undefined })).toMatchObject({ banner: 'notGranted', versionSupport: 'unknown' })
		// Even offline, read-only or busy: no grant, no action.
		expect(dotfilesTabView({ ...ready, granted: false, online: false, role: 'ro', lastCode: 'busy' })).toMatchObject({ actions: 'none' })
	})

	it('does not lock a granted machine on a stale inventory version', () => {
		expect(dotfilesTabView({ ...ready, version: '1.0.0-beta.5' })).toMatchObject({ banner: null, actions: 'all' })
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
