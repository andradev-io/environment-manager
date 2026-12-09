import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useDotfilesPlan, useDotfilesUnlink } from './usePhaseE'
import { jsonResponse, routeFetch, callsTo } from '../test-utils/fetchRoutes'
import { PLAN_A, planAnswer, unlinkPreview } from '../components/dotfiles/dotfilesFixtures'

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
