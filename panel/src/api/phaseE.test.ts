import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
	MIN_DOTFILES_VERSION,
	changedDotfilesEntries,
	compareVersions,
	dotfilesEntryKeys,
	dotfilesFailureOf,
	dotfilesVersionSupport,
	fetchDotfilesPlan,
	fetchDotfilesStatus,
	isPlanId,
	isTotpCode,
	isUsablePlan,
	linkDotfiles,
	planChangedPlan,
	pullDotfiles,
	stoppedEntries,
	unlinkDotfiles,
} from './phaseE'
import type { DotfilesEntry, DotfilesMode } from './phaseE'
import { ApiError } from './http'
import {
	PLAN_A,
	PLAN_B,
	changedPlan,
	planAnswer,
	planChangedAnswer,
	pullUpToDate,
	statusAnswer,
	touchedPlan,
} from '../components/dotfiles/dotfilesFixtures'

describe('api/phaseE versions', () => {
	it('ranks a release above its prereleases', () => {
		expect(compareVersions('1.0.0', '1.0.0-beta.6')).toBe(1)
		expect(compareVersions('1.0.0-beta.6', '1.0.0')).toBe(-1)
		expect(compareVersions('1.0.0-rc.1', '1.0.0')).toBe(-1)
	})

	it('compares numeric prerelease identifiers as numbers: beta.10 is above beta.6', () => {
		expect(compareVersions('1.0.0-beta.10', '1.0.0-beta.6')).toBe(1)
		expect(compareVersions('1.0.0-beta.6', '1.0.0-beta.10')).toBe(-1)
		expect(compareVersions('1.0.0-beta.2', '1.0.0-beta.11')).toBe(-1)
	})

	it('follows the rest of SemVer 2.0 precedence', () => {
		// Numeric identifiers rank below alphanumeric ones.
		expect(compareVersions('1.0.0-1', '1.0.0-alpha')).toBe(-1)
		// A longer list of equal identifiers ranks higher.
		expect(compareVersions('1.0.0-beta', '1.0.0-beta.1')).toBe(-1)
		// Alphanumeric identifiers compare in ASCII order.
		expect(compareVersions('1.0.0-alpha', '1.0.0-beta')).toBe(-1)
		expect(compareVersions('1.0.0-beta', '1.0.0-Beta')).toBe(1)
		// The core compares as numbers, not text.
		expect(compareVersions('1.10.0', '1.9.0')).toBe(1)
		expect(compareVersions('2.0.0', '10.0.0')).toBe(-1)
		// Numbers past 2^53 still compare exactly.
		expect(compareVersions('1.0.0-beta.90071992547409931', '1.0.0-beta.90071992547409930')).toBe(1)
		// A tag's leading v is accepted.
		expect(compareVersions('v1.0.0-beta.6', '1.0.0-beta.6')).toBe(0)
		expect(compareVersions('1.2.3', '1.2.3')).toBe(0)
	})

	it('answers null for text that is not a version', () => {
		for (const garbage of ['banana', '', 'dev', '1.0', '1.0.0.0', '01.0.0', '1.0.0-beta.06', '1.0.0-', '1.0.0+build.1', ' 1.0.0', 'V1.0.0']) {
			expect(compareVersions(garbage, '1.0.0'), garbage).toBeNull()
			expect(compareVersions('1.0.0', garbage), garbage).toBeNull()
		}
	})

	it('refuses an overlong version at once: the machine supplies it', () => {
		const hostile = `1.0.0-${'1'.repeat(200_000)}!`
		const started = performance.now()
		expect(compareVersions(hostile, MIN_DOTFILES_VERSION)).toBeNull()
		expect(dotfilesVersionSupport(hostile)).toBe('unknown')
		expect(dotfilesVersionSupport(`1.0.0-beta.${'9'.repeat(60)}`)).toBe('unknown')
		expect(performance.now() - started).toBeLessThan(1000)
	})

	it('applies the version rule: dev builds supported, older releases too old, garbage unknown', () => {
		expect(MIN_DOTFILES_VERSION).toBe('1.0.0-beta.11')
		expect(dotfilesVersionSupport('dev')).toBe('supported')
		expect(dotfilesVersionSupport('')).toBe('supported')
		expect(dotfilesVersionSupport(MIN_DOTFILES_VERSION)).toBe('supported')
		expect(dotfilesVersionSupport('1.0.0-beta.11')).toBe('supported')
		expect(dotfilesVersionSupport('v1.0.0')).toBe('supported')
		expect(dotfilesVersionSupport('1.0.0-beta.10')).toBe('too_old')
		expect(dotfilesVersionSupport('0.9.9')).toBe('too_old')
		expect(dotfilesVersionSupport('banana')).toBe('unknown')
		expect(dotfilesVersionSupport('1.0.0-beta.11 (patched)')).toBe('unknown')
		expect(dotfilesVersionSupport(undefined)).toBe('unknown')
		expect(dotfilesVersionSupport(null)).toBe('unknown')
	})
})

describe('api/phaseE answers', () => {
	it('accepts only 64 lower-case hex digits as a plan id', () => {
		expect(isPlanId(PLAN_A)).toBe(true)
		expect(isPlanId(PLAN_B)).toBe(true)
		expect(isPlanId(PLAN_A.toUpperCase())).toBe(false)
		expect(isPlanId(PLAN_A.slice(1))).toBe(false)
		expect(isPlanId(`${PLAN_A}0`)).toBe(false)
		expect(isPlanId(`${PLAN_A.slice(1)}g`)).toBe(false)
		expect(isPlanId(42)).toBe(false)
	})

	it('accepts a plan only with a plan id, the mode asked for and counts', () => {
		expect(isUsablePlan(planAnswer())).toBe(true)
		expect(isUsablePlan(planAnswer(), 'link')).toBe(true)
		expect(isUsablePlan(planAnswer(PLAN_A, 'copy'), 'link')).toBe(false)
		expect(isUsablePlan({ ...planAnswer(), planId: 'nope' })).toBe(false)
		expect(isUsablePlan({ ...planAnswer(), mode: 'hardlink' })).toBe(false)
		expect(isUsablePlan({ ...planAnswer(), entries: null })).toBe(true)
		expect(isUsablePlan({ ...planAnswer(), entries: 'x' })).toBe(false)
		expect(isUsablePlan({ ...planAnswer(), counts: undefined })).toBe(false)
		expect(isUsablePlan(null)).toBe(false)
	})

	it('reads the new plan from a 409 plan_changed answer only', () => {
		const body = planChangedAnswer()
		const err = new ApiError(409, body.error, body.code, body)
		expect(planChangedPlan(err)?.planId).toBe(PLAN_B)
		expect(planChangedPlan(err, 'link')?.planId).toBe(PLAN_B)
		expect(planChangedPlan(err, 'copy')).toBeNull()

		expect(planChangedPlan(new ApiError(409, 'busy', 'busy', body))).toBeNull()
		expect(planChangedPlan(new ApiError(400, body.error, 'plan_changed', body))).toBeNull()
		expect(planChangedPlan(new ApiError(409, body.error, 'plan_changed'))).toBeNull()
		const badPlan = planChangedAnswer({ ...changedPlan, planId: 'not-an-id' })
		expect(planChangedPlan(new ApiError(409, badPlan.error, badPlan.code, badPlan))).toBeNull()
		expect(planChangedPlan(new Error('the plan changed'))).toBeNull()
	})

	it('reads the partial result of a 504 stopped answer only', () => {
		const done = { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', op: 'ok' }
		const result = { machine: 'devbox', mode: 'link', planId: PLAN_A, entries: [done, 'not an entry'], counts: { changed: 0, ok: 1, skipped: 0, failed: 0 } }
		const body = { error: 'the machine stopped before it finished', code: 'stopped', result }
		expect(stoppedEntries(new ApiError(504, body.error, body.code, body))).toEqual([done])

		expect(stoppedEntries(new ApiError(504, body.error, 'timeout', body))).toEqual([])
		expect(stoppedEntries(new ApiError(409, body.error, 'stopped', body))).toEqual([])
		expect(stoppedEntries(new ApiError(504, body.error, 'stopped'))).toEqual([])
		expect(stoppedEntries(new ApiError(504, body.error, 'stopped', { ...body, result: [result] }))).toEqual([])
		expect(stoppedEntries(new ApiError(504, body.error, 'stopped', { ...body, result: { ...result, entries: null } }))).toEqual([])
		expect(stoppedEntries(new Error('stopped'))).toEqual([])
	})

	it('keys entries by where they point and marks what differs', () => {
		const before = planAnswer().entries
		const after = changedPlan.entries
		const keys = dotfilesEntryKeys(after)
		expect(new Set(keys).size).toBe(after.length)
		expect(dotfilesEntryKeys(before)).toEqual(keys)
		// Only ~/.ssh/config differs: now in the way and moved aside.
		expect([...changedDotfilesEntries(before, after)]).toEqual([keys[2]])
		expect(changedDotfilesEntries(after, after).size).toBe(0)
		// A new entry counts as changed.
		const added = [...after, { src: 'x/.inputrc', dest: '~/.inputrc', target: '~/.inputrc', state: 'missing', op: 'would-linked' }]
		expect(changedDotfilesEntries(after, added).size).toBe(1)
	})

	// Each compared field on its own: the state, the reason and whether the
	// entry failed each mark exactly that entry.
	it('marks an entry that differs only in its state, its reason or whether it failed', () => {
		const before = planAnswer().entries
		const keys = dotfilesEntryKeys(before)

		// ~/.gitconfig goes from a file in the way to a wrong link: it still
		// moves something aside and would be linked, so only the state tells.
		const stateOnly = before.map((e, i) => (i === 1 ? { ...e, state: 'wrong-link' } : e))
		expect([...changedDotfilesEntries(before, stateOnly)]).toEqual([keys[1]])

		// motd is still refused, for another reason.
		const reasonOnly = before.map((e, i) => (i === 3 ? { ...e, reason: 'other' } : e))
		expect([...changedDotfilesEntries(before, reasonOnly)]).toEqual([keys[3]])

		// motd no longer counts as failed (failed is left out when false).
		const failedOnly = before.map((e, i) => (i === 3 ? Object.fromEntries(Object.entries(e).filter(([k]) => k !== 'failed')) as DotfilesEntry : e))
		expect([...changedDotfilesEntries(before, failedOnly)]).toEqual([keys[3]])
		expect([...changedDotfilesEntries(failedOnly, before)]).toEqual([keys[3]])
	})

	it('never marks an entry whose backup differs only in the time in its name', () => {
		// Every plan names its backups with the time it was made, so a second
		// plan names the same backup anew: that alone is no change.
		const before = planAnswer().entries
		expect(changedDotfilesEntries(before, touchedPlan.entries).size).toBe(0)
		const renamed = before.map((e) => ('backup' in e ? { ...e, backup: '.gitconfig.envmgr-bak-20261209-101530-2' } : e))
		expect(changedDotfilesEntries(before, renamed).size).toBe(0)

		// Whether something is moved aside is a change, both ways.
		const keys = dotfilesEntryKeys(before)
		const noBackup = before.map((e) => Object.fromEntries(Object.entries(e).filter(([k]) => k !== 'backup')) as DotfilesEntry)
		expect([...changedDotfilesEntries(before, noBackup)]).toEqual([keys[1]])
		expect([...changedDotfilesEntries(noBackup, before)]).toEqual([keys[1]])
		const emptyBackup = before.map((e) => ('backup' in e ? { ...e, backup: '' } : e))
		expect([...changedDotfilesEntries(before, emptyBackup)]).toEqual([keys[1]])
	})

	it('accepts only 6 digits as a TOTP code', () => {
		expect(isTotpCode('123456')).toBe(true)
		for (const bad of ['12345', '1234567', '12345a', ' 123456', '', 123456, null]) {
			expect(isTotpCode(bad), String(bad)).toBe(false)
		}
	})

	it('keeps the status, code and message of a failure', () => {
		expect(dotfilesFailureOf(new ApiError(409, 'agent is offline', 'offline'))).toEqual({ status: 409, code: 'offline', message: 'agent is offline' })
		expect(dotfilesFailureOf(new ApiError(400, 'invalid plan id'))).toEqual({ status: 400, code: null, message: 'invalid plan id' })
		expect(dotfilesFailureOf(new TypeError('Failed to fetch'))).toEqual({ status: 0, code: null, message: 'Failed to fetch' })
	})
})

describe('api/phaseE calls', () => {
	let originalCookie: string

	beforeEach(() => {
		originalCookie = document.cookie
		document.cookie = 'envmgr_csrf=test-csrf-token; path=/'
		vi.stubGlobal('fetch', vi.fn())
	})

	afterEach(() => {
		document.cookie = originalCookie
		vi.restoreAllMocks()
	})

	function mockFetchResponse(body: unknown, status = 200) {
		vi.mocked(fetch).mockResolvedValueOnce({
			ok: status >= 200 && status < 300,
			status,
			statusText: status === 200 ? 'OK' : 'Error',
			json: async () => body,
		} as Response)
	}

	// expectPost checks one call: the URL, POST, the CSRF header, and the
	// exact body with exactly these keys (the hub refuses any other key).
	function expectPost(url: string, body: Record<string, unknown>) {
		const calls = vi.mocked(fetch).mock.calls
		expect(calls).toHaveLength(1)
		const [input, init] = calls[0]
		expect(input).toBe(url)
		expect(init?.method).toBe('POST')
		expect(init?.headers).toEqual(expect.objectContaining({ 'X-CSRF-Token': 'test-csrf-token' }))
		const sent = JSON.parse(init?.body as string) as Record<string, unknown>
		expect(sent).toEqual(body)
		expect(Object.keys(sent).sort()).toEqual(Object.keys(body).sort())
	}

	it('status POSTs an empty body to the machine path', async () => {
		mockFetchResponse(statusAnswer)
		const res = await fetchDotfilesStatus('my box')
		expect(res.counts.total).toBe(3)
		expectPost('/api/v1/machines/my%20box/dotfiles/status', {})
	})

	it('plan POSTs the mode only', async () => {
		mockFetchResponse(planAnswer(PLAN_A, 'copy'))
		await fetchDotfilesPlan('devbox', 'copy')
		expectPost('/api/v1/machines/devbox/dotfiles/plan', { mode: 'copy' })
	})

	it('plan refuses an unknown mode without a request', async () => {
		await expect(fetchDotfilesPlan('devbox', 'hardlink' as DotfilesMode)).rejects.toThrow('invalid mode')
		expect(fetch).not.toHaveBeenCalled()
	})

	it('pull POSTs an empty body', async () => {
		mockFetchResponse(pullUpToDate)
		const res = await pullDotfiles('devbox')
		expect(res.pulled).toEqual({ from: '3f2a9c1d0e4b', to: '3f2a9c1d0e4b' })
		expectPost('/api/v1/machines/devbox/dotfiles/pull', {})
	})

	it('link POSTs exactly the plan id, the mode and the TOTP code', async () => {
		mockFetchResponse({ machine: 'devbox', mode: 'link', planId: PLAN_A, entries: null, counts: { changed: 0, ok: 0, skipped: 0, failed: 0 } })
		await linkDotfiles('devbox', { planId: PLAN_A, mode: 'link', totpCode: '123456' })
		expectPost('/api/v1/machines/devbox/dotfiles/link', { planId: PLAN_A, mode: 'link', totpCode: '123456' })
	})

	it('link sends the link mode when none is given', async () => {
		mockFetchResponse({ machine: 'devbox', mode: 'link', planId: PLAN_A, entries: null, counts: { changed: 0, ok: 0, skipped: 0, failed: 0 } })
		await linkDotfiles('devbox', { planId: PLAN_A, totpCode: '123456' })
		expectPost('/api/v1/machines/devbox/dotfiles/link', { planId: PLAN_A, mode: 'link', totpCode: '123456' })
	})

	it('link drops any extra field a caller slips in', async () => {
		mockFetchResponse({ machine: 'devbox', mode: 'link', planId: PLAN_A, entries: null, counts: { changed: 0, ok: 0, skipped: 0, failed: 0 } })
		const sneaky = { planId: PLAN_A, mode: 'link', totpCode: '123456', path: '/etc', dir: '/tmp', entries: ['x'] } as unknown as Parameters<typeof linkDotfiles>[1]
		await linkDotfiles('devbox', sneaky)
		expectPost('/api/v1/machines/devbox/dotfiles/link', { planId: PLAN_A, mode: 'link', totpCode: '123456' })
	})

	it('link refuses a malformed plan id, mode or code without a request', async () => {
		await expect(linkDotfiles('devbox', { planId: 'abc', mode: 'link', totpCode: '123456' })).rejects.toThrow('invalid plan id')
		await expect(linkDotfiles('devbox', { planId: PLAN_A.toUpperCase(), mode: 'link', totpCode: '123456' })).rejects.toThrow('invalid plan id')
		await expect(linkDotfiles('devbox', { planId: PLAN_A, mode: 'hardlink' as DotfilesMode, totpCode: '123456' })).rejects.toThrow('invalid mode')
		await expect(linkDotfiles('devbox', { planId: PLAN_A, mode: 'link', totpCode: '12345' })).rejects.toThrow('TOTP')
		await expect(linkDotfiles('devbox', { planId: PLAN_A, mode: 'link', totpCode: '' })).rejects.toThrow('TOTP')
		expect(fetch).not.toHaveBeenCalled()
	})

	it('unlink POSTs the dry-run flag only, and a dry run unless told exactly false', async () => {
		mockFetchResponse({ machine: 'devbox', dryRun: true, recorded: 0, entries: null, counts: { unlinked: 0, restored: 0, kept: 0, gone: 0, failed: 0 } })
		await unlinkDotfiles('devbox', true)
		expectPost('/api/v1/machines/devbox/dotfiles/unlink', { dryRun: true })

		vi.mocked(fetch).mockClear()
		mockFetchResponse({ machine: 'devbox', dryRun: true, recorded: 0, entries: null, counts: { unlinked: 0, restored: 0, kept: 0, gone: 0, failed: 0 } })
		await unlinkDotfiles('devbox', undefined as unknown as boolean)
		expectPost('/api/v1/machines/devbox/dotfiles/unlink', { dryRun: true })

		vi.mocked(fetch).mockClear()
		mockFetchResponse({ machine: 'devbox', dryRun: false, recorded: 0, entries: null, counts: { unlinked: 0, restored: 0, kept: 0, gone: 0, failed: 0 } })
		await unlinkDotfiles('devbox', false)
		expectPost('/api/v1/machines/devbox/dotfiles/unlink', { dryRun: false })
	})

	it('surfaces the code and the new plan of a 409 plan_changed answer', async () => {
		mockFetchResponse(planChangedAnswer(), 409)
		const failure = await linkDotfiles('devbox', { planId: PLAN_A, mode: 'link', totpCode: '123456' }).catch((err: unknown) => err)
		expect(failure).toBeInstanceOf(ApiError)
		expect((failure as ApiError).code).toBe('plan_changed')
		expect(planChangedPlan(failure)?.planId).toBe(PLAN_B)
	})
})
