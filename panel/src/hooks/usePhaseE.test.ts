import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useDotfilesPlan, useDotfilesUnlink } from './usePhaseE'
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
