import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useDotfilesPlan, useDotfilesPull, useDotfilesUnlink } from './usePhaseE'
import { jsonResponse, routeFetch, callsTo } from '../test-utils/fetchRoutes'
import { PLAN_A, planAnswer, unlinkPreview, unlinkPreviewWithoutFlag } from '../components/dotfiles/dotfilesFixtures'

const BASE = '/api/v1/machines/devbox/dotfiles'

describe('hooks/usePhaseE', () => {
	beforeEach(() => {
		routeFetch({
			[`POST ${BASE}/plan`]: () => jsonResponse(planAnswer()),
			[`POST ${BASE}/link`]: () => jsonResponse({ machine: 'devbox', mode: 'link', planId: PLAN_A, entries: null, counts: { changed: 0, ok: 0, skipped: 0, failed: 0 } }),
			[`POST ${BASE}/unlink`]: () => jsonResponse(unlinkPreview),
		})
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('links nothing before a plan was shown', async () => {
		const { result } = renderHook(() => useDotfilesPlan('devbox'))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.link('123456')
		})

		expect(outcome).toBeNull()
		expect(fetch).not.toHaveBeenCalled()
	})

	it('links the plan it showed, in its mode, and nothing after a reset', async () => {
		const { result } = renderHook(() => useDotfilesPlan('devbox'))

		await act(async () => {
			await result.current.load('link')
		})
		expect(result.current.plan?.planId).toBe(PLAN_A)
		await act(async () => {
			await result.current.link('123456')
		})
		expect(callsTo(`POST ${BASE}/link`)).toEqual([{ planId: PLAN_A, mode: 'link', totpCode: '123456' }])

		act(() => {
			result.current.reset()
		})
		await act(async () => {
			await result.current.link('654321')
		})
		expect(callsTo(`POST ${BASE}/link`)).toHaveLength(1)
	})

	it('links nothing with a malformed code', async () => {
		const { result } = renderHook(() => useDotfilesPlan('devbox'))

		await act(async () => {
			await result.current.load('link')
		})
		for (const bad of ['12345', '1234567', '12345a', '']) {
			let outcome: unknown
			await act(async () => {
				outcome = await result.current.link(bad)
			})
			expect(outcome, bad).toBeNull()
		}
		expect(callsTo(`POST ${BASE}/link`)).toEqual([])
		expect(result.current.plan?.planId).toBe(PLAN_A)
		expect(result.current.failure).toBeNull()
	})

	// Defense in depth: load and planChangedPlan keep only a usable plan in
	// the hook's mode, so only a plan changed in place reaches this guard.
	it.each([
		['is in another mode than the hook', (p: Record<string, unknown>) => {
			p.mode = 'copy'
		}],
		['has a malformed plan id', (p: Record<string, unknown>) => {
			p.planId = 'nope'
		}],
	])('links nothing when the plan it holds %s', async (_name, spoil) => {
		const { result } = renderHook(() => useDotfilesPlan('devbox'))
		await act(async () => {
			await result.current.load('link')
		})
		expect(result.current.plan?.planId).toBe(PLAN_A)
		spoil(result.current.plan as unknown as Record<string, unknown>)

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.link('123456')
		})

		expect(outcome).toBeNull()
		expect(callsTo(`POST ${BASE}/link`)).toEqual([])
		expect(result.current.failure).toBeNull()
	})

	it('says a failed real write may have changed the machine only when its effect is unknown', async () => {
		const answers: Record<string, () => Response> = {
			timeout: () => jsonResponse({ error: 'timeout', code: 'timeout' }, 504),
			busy: () => jsonResponse({ error: 'busy', code: 'busy' }, 409),
			wrongCode: () => jsonResponse({ error: 'invalid TOTP code' }, 401),
		}
		let next = answers.timeout
		routeFetch({
			[`POST ${BASE}/plan`]: () => jsonResponse(planAnswer()),
			[`POST ${BASE}/link`]: () => next(),
		})
		const { result } = renderHook(() => useDotfilesPlan('devbox'))

		const linkWith = async (answer: () => Response) => {
			next = answer
			await act(async () => {
				await result.current.load('link')
			})
			let outcome: unknown
			await act(async () => {
				outcome = await result.current.link('123456')
			})
			return outcome
		}

		expect(await linkWith(answers.timeout)).toEqual({ ok: false, failure: { status: 504, code: 'timeout', message: 'timeout' }, mayHaveChanged: true })
		expect(result.current.plan).toBeNull()
		expect(await linkWith(answers.busy)).toEqual({ ok: false, failure: { status: 409, code: 'busy', message: 'busy' }, mayHaveChanged: false })
		expect(result.current.plan?.planId).toBe(PLAN_A)
		expect(await linkWith(answers.wrongCode)).toEqual({ ok: false, failure: { status: 401, code: null, message: 'invalid TOTP code' }, mayHaveChanged: false })
		expect(result.current.plan?.planId).toBe(PLAN_A)
	})

	// Every failed real write, by whether the machine may have changed: a 504
	// not_delivered never reached it (the hub claimed the job before any poll
	// took it); a timeout, a stop, an answer the hub refused, a failure without
	// a code it knows and an internal error leave the effect unknown.
	it.each([
		['not_delivered', 504, false],
		['timeout', 504, true],
		['stopped', 504, true],
		['invalid_answer', 502, true],
		['failed', 502, true],
		['git_failed', 502, true],
		['relay_error', 500, true],
		['busy', 409, false],
		['locked', 409, false],
		['offline', 409, false],
	])('classifies a link answered %s (%i) as mayHaveChanged %s', async (code, status, mayHaveChanged) => {
		routeFetch({
			[`POST ${BASE}/plan`]: () => jsonResponse(planAnswer()),
			[`POST ${BASE}/link`]: () => jsonResponse({ error: 'the hub text', code }, status),
		})
		const { result } = renderHook(() => useDotfilesPlan('devbox'))
		await act(async () => {
			await result.current.load('link')
		})

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.link('123456')
		})

		expect(outcome).toEqual({ ok: false, failure: { status, code, message: 'the hub text' }, mayHaveChanged })
		// A write that may have run drops the plan it showed; one that never
		// ran keeps it for a new code.
		expect(result.current.plan?.planId).toBe(mayHaveChanged ? undefined : PLAN_A)
		expect(result.current.notice).toBe(mayHaveChanged ? 'stale' : null)
	})

	it.each([
		['not_delivered', 504, false],
		['timeout', 504, true],
		['stopped', 504, true],
		['invalid_answer', 502, true],
	])('classifies a real unlink answered %s (%i) as mayHaveChanged %s', async (code, status, mayHaveChanged) => {
		routeFetch({
			[`POST ${BASE}/unlink`]: (init) => {
				const { dryRun } = JSON.parse(init?.body as string) as { dryRun: boolean }
				return dryRun ? jsonResponse(unlinkPreview) : jsonResponse({ error: 'the hub text', code }, status)
			},
		})
		const { result } = renderHook(() => useDotfilesUnlink('devbox'))
		await act(async () => {
			await result.current.start()
		})

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.confirm()
		})

		expect(outcome).toEqual({ ok: false, failure: { status, code, message: 'the hub text' }, mayHaveChanged })
		expect(result.current.preview === null).toBe(mayHaveChanged)
		expect(result.current.notice).toBe(mayHaveChanged ? 'stale' : null)
	})

	it.each([
		['not_delivered', 504, false],
		['git_timeout', 502, true],
		['timeout', 504, true],
	])('classifies a pull answered %s (%i) as mayHaveChanged %s', async (code, status, mayHaveChanged) => {
		routeFetch({ [`POST ${BASE}/pull`]: () => jsonResponse({ error: 'the hub text', code }, status) })
		const { result } = renderHook(() => useDotfilesPull('devbox'))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.pull()
		})

		expect(outcome).toEqual({ ok: false, failure: { status, code, message: 'the hub text' }, mayHaveChanged })
	})

	it('never unlinks for real after a preview that is not a dry run', async () => {
		routeFetch({ [`POST ${BASE}/unlink`]: () => jsonResponse(unlinkPreviewWithoutFlag) })
		const { result } = renderHook(() => useDotfilesUnlink('devbox'))

		await act(async () => {
			await result.current.start()
		})
		expect(result.current.preview).not.toBeNull()
		let outcome: unknown
		await act(async () => {
			outcome = await result.current.confirm()
		})
		expect(outcome).toBeNull()
		expect(callsTo(`POST ${BASE}/unlink`)).toEqual([{ dryRun: true }])
	})

	it('never unlinks for real before the dry run answered', async () => {
		const { result } = renderHook(() => useDotfilesUnlink('devbox'))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.confirm()
		})
		expect(outcome).toBeNull()
		expect(fetch).not.toHaveBeenCalled()

		await act(async () => {
			await result.current.start()
		})
		await act(async () => {
			await result.current.confirm()
		})
		expect(callsTo(`POST ${BASE}/unlink`)).toEqual([{ dryRun: true }, { dryRun: false }])
	})

	it('changes nothing after the tab went away', async () => {
		let release: (r: Response) => void = () => {}
		routeFetch({ [`POST ${BASE}/plan`]: () => new Promise<Response>((resolve) => { release = resolve }) })
		const { result, unmount } = renderHook(() => useDotfilesPlan('devbox'))

		let pendingLoad: Promise<unknown> = Promise.resolve()
		act(() => {
			pendingLoad = result.current.load('link')
		})
		unmount()
		release(jsonResponse(planAnswer()))

		expect(await pendingLoad).toBeNull()
	})
})
