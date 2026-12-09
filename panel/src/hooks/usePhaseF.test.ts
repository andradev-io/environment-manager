import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import {
	PACKAGES_POLL_MS,
	usePackagesCancel,
	usePackagesCreate,
	usePackagesOptions,
	usePackagesPolling,
	usePackagesRequest,
	usePackagesRequests,
	usePackagesSend,
} from './usePhaseF'
import type { PackageRequest, PackagesSelection } from '../api/phaseF'
import { jsonResponse, pending, routeFetch, callsTo } from '../test-utils/fetchRoutes'
import {
	CREATE,
	LIST,
	MACHINE,
	OPTIONS,
	REQ_A,
	REQ_B,
	cancelOf,
	createdRequest,
	errorBody,
	getOne,
	heldRequest,
	listAnswer,
	optionsAnswer,
	request,
	sendTo,
} from '../components/packages/packagesFixtures'

const groups: PackagesSelection = { kind: 'groups', names: ['base'] }
const names: PackagesSelection = { kind: 'names', names: ['git', 'jq'] }

// keysSent lists the Idempotency-Key of every call to one route, in order.
function keysSent(route: string): (string | undefined)[] {
	return vi.mocked(fetch).mock.calls
		.filter(([input, init]) => `${init?.method ?? 'GET'} ${String(input)}` === route)
		.map(([, init]) => (init?.headers as Record<string, string> | undefined)?.['Idempotency-Key'])
}

describe('hooks/usePhaseF writes', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('creates nothing without a valid selection and a 6-digit code', async () => {
		routeFetch({ [CREATE]: () => jsonResponse(createdRequest, 202) })
		const { result } = renderHook(() => usePackagesCreate(MACHINE))

		const bad: [PackagesSelection, string][] = [
			[{ kind: 'groups', names: [] }, '123456'],
			[{ kind: 'names', names: ['git', 'git'] }, '123456'],
			[{ kind: 'names', names: ['../x'] }, '123456'],
			[groups, '12345'],
			[groups, '12345a'],
			[groups, ''],
		]
		for (const [selection, code] of bad) {
			let outcome: unknown
			await act(async () => {
				outcome = await result.current.create(selection, code)
			})
			expect(outcome, JSON.stringify([selection, code])).toBeNull()
		}
		expect(fetch).not.toHaveBeenCalled()
	})

	it('answers a created request as coming from the machine', async () => {
		routeFetch({ [CREATE]: () => jsonResponse(createdRequest, 202) })
		const { result } = renderHook(() => usePackagesCreate(MACHINE))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.create(groups, '123456')
		})
		expect(outcome).toEqual({ ok: true, request: createdRequest, from: 'request' })
		expect(callsTo(CREATE)).toEqual([{ packageGroups: ['base'], totpCode: '123456' }])
		expect(result.current.failure).toBeNull()
		expect(result.current.running).toBe(false)
	})

	it('reuses the key only to repeat a request that got no answer', async () => {
		let next: () => Response | Promise<Response> = () => Promise.reject(new TypeError('Failed to fetch'))
		routeFetch({ [CREATE]: () => next() })
		const { result } = renderHook(() => usePackagesCreate(MACHINE))
		const create = async (selection: PackagesSelection, code: string) => {
			let outcome: unknown
			await act(async () => {
				outcome = await result.current.create(selection, code)
			})
			return outcome
		}

		// 1: no answer. 2: the same request again: same key, the hub replays.
		expect(await create(groups, '123456')).toMatchObject({ ok: false, failure: { status: 0 } })
		next = () => jsonResponse(createdRequest, 202)
		expect(await create(groups, '123456')).toMatchObject({ ok: true })
		// 3: the same request after an answer: a new key.
		expect(await create(groups, '123456')).toMatchObject({ ok: true })
		// 4: no answer. 5: another code (another body): a new key.
		next = () => Promise.reject(new TypeError('Failed to fetch'))
		await create(groups, '123456')
		next = () => jsonResponse(errorBody('request_open'), 409)
		await create(groups, '654321')
		// 6: the request after a refusal (an answer): a new key.
		await create(groups, '654321')
		// 7: no answer. 8: other names: a new key.
		next = () => Promise.reject(new TypeError('Failed to fetch'))
		await create(groups, '111111')
		await create(names, '111111')

		const keys = keysSent(CREATE)
		expect(keys).toHaveLength(8)
		for (const key of keys) {
			expect(key).toMatch(/^panel-[0-9a-f]{32}$/)
		}
		expect(keys[1]).toBe(keys[0])
		expect(new Set([keys[0], keys[2], keys[3], keys[4], keys[5], keys[6], keys[7]]).size).toBe(7)
	})

	it('names an unknown package only when the request asked for it', async () => {
		let named = 'jq'
		routeFetch({ [CREATE]: () => jsonResponse(errorBody('unknown_package', { name: named }), 409) })
		const { result } = renderHook(() => usePackagesCreate(MACHINE))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.create(names, '123456')
		})
		expect(outcome).toMatchObject({ ok: false, failure: { status: 409, code: 'unknown_package', name: 'jq' } })
		named = 'ripgrep'
		await act(async () => {
			outcome = await result.current.create(names, '654321')
		})
		expect(outcome).toMatchObject({ ok: false, failure: { code: 'unknown_package', name: null } })
		expect(result.current.failure).toMatchObject({ code: 'unknown_package', name: null })
	})

	it('sends only a held request, with its TOTP code', async () => {
		routeFetch({ [sendTo(REQ_B)]: () => jsonResponse(request({ id: REQ_B, state: 'requested' }), 202) })
		const { result } = renderHook(() => usePackagesSend(MACHINE))
		const held = heldRequest as unknown as PackageRequest

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.send({ ...held, state: 'requested' }, '123456')
		})
		expect(outcome).toBeNull()
		await act(async () => {
			outcome = await result.current.send(held, '12345')
		})
		expect(outcome).toBeNull()
		expect(fetch).not.toHaveBeenCalled()

		await act(async () => {
			outcome = await result.current.send(held, '123456')
		})
		expect(outcome).toMatchObject({ ok: true, from: 'request', request: { id: REQ_B, state: 'requested' } })
		expect(callsTo(sendTo(REQ_B))).toEqual([{ totpCode: '123456' }])
		expect(keysSent(sendTo(REQ_B))[0]).toMatch(/^panel-[0-9a-f]{32}$/)
	})

	it('cancels a held draft on the hub only and any other request on the machine', async () => {
		routeFetch({
			[cancelOf(REQ_B)]: () => jsonResponse(request({ id: REQ_B, state: 'cancelled', reason: 'by_parent' })),
			[cancelOf(REQ_A)]: () => jsonResponse(request({ id: REQ_A, state: 'cancelled', reason: 'by_parent' })),
		})
		const { result } = renderHook(() => usePackagesCancel(MACHINE))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.cancel(heldRequest as unknown as PackageRequest)
		})
		expect(outcome).toMatchObject({ ok: true, from: 'hub', request: { id: REQ_B, state: 'cancelled' } })
		await act(async () => {
			outcome = await result.current.cancel(request() as unknown as PackageRequest)
		})
		expect(outcome).toMatchObject({ ok: true, from: 'cancel' })
		expect(callsTo(cancelOf(REQ_B))).toEqual([{}])
		expect(callsTo(cancelOf(REQ_A))).toEqual([{}])
	})

	it('keeps the failure of a refused cancel until a reset', async () => {
		routeFetch({ [cancelOf(REQ_A)]: () => jsonResponse(errorBody('running'), 409) })
		const { result } = renderHook(() => usePackagesCancel(MACHINE))

		await act(async () => {
			await result.current.cancel(request({ state: 'running' }) as unknown as PackageRequest)
		})
		expect(result.current.failure).toMatchObject({ status: 409, code: 'running' })
		act(() => {
			result.current.reset()
		})
		expect(result.current.failure).toBeNull()
	})
})

describe('hooks/usePhaseF reads', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('loads the list on mount and keeps the last list after a failed refresh', async () => {
		let next = () => jsonResponse(listAnswer(createdRequest, heldRequest, { id: 'bad' }))
		routeFetch({ [LIST]: () => next() })
		const { result } = renderHook(() => usePackagesRequests(MACHINE))

		await act(async () => {})
		expect(result.current.loaded).toBe(true)
		expect(result.current.requests.map((r) => r.state)).toEqual(['requested', 'held'])

		next = () => jsonResponse(errorBody('not_found'), 404)
		await act(async () => {
			await result.current.refresh()
		})
		expect(result.current.failure).toMatchObject({ status: 404, code: 'not_found' })
		expect(result.current.requests).toHaveLength(2)
		expect(result.current.loaded).toBe(true)
	})

	it('polls only when no read is on the way', async () => {
		routeFetch({ [LIST]: () => pending() })
		const { result } = renderHook(() => usePackagesRequests(MACHINE))

		await act(async () => {})
		expect(callsTo(LIST)).toHaveLength(1)
		act(() => {
			result.current.poll()
			result.current.poll()
		})
		expect(callsTo(LIST)).toHaveLength(1)
		act(() => {
			void result.current.refresh()
		})
		expect(callsTo(LIST)).toHaveLength(2)
	})

	it('refuses an answer about another request', async () => {
		routeFetch({ [getOne(REQ_A)]: () => jsonResponse(request({ id: REQ_B })) })
		const { result } = renderHook(() => usePackagesRequest(MACHINE, REQ_A))

		await act(async () => {})
		expect(result.current.request).toBeNull()
		expect(result.current.failure).toMatchObject({ code: 'invalid_answer' })

		act(() => {
			result.current.show(request({ id: REQ_B }) as unknown as PackageRequest)
		})
		expect(result.current.request).toBeNull()
		act(() => {
			result.current.show(request({ id: REQ_A, state: 'cancelled' }) as unknown as PackageRequest)
		})
		expect(result.current.request).toMatchObject({ id: REQ_A, state: 'cancelled' })
		expect(result.current.failure).toBeNull()
	})

	it('reads no request for an id that is not one', async () => {
		routeFetch({})
		renderHook(() => usePackagesRequest(MACHINE, '../../tokens'))
		await act(async () => {})
		expect(fetch).not.toHaveBeenCalled()
	})

	it('loads the options as an answer from the machine, and refuses a malformed one', async () => {
		let next = () => jsonResponse(optionsAnswer)
		routeFetch({ [OPTIONS]: () => next() })
		const { result } = renderHook(() => usePackagesOptions(MACHINE))

		let outcome: unknown
		await act(async () => {
			outcome = await result.current.load()
		})
		expect(outcome).toEqual({ ok: true, request: null, from: 'options' })
		expect(result.current.options?.catalog.names).toContain('git')
		expect(callsTo(OPTIONS)).toEqual([{}])

		next = () => jsonResponse({ file: null })
		await act(async () => {
			outcome = await result.current.load()
		})
		expect(outcome).toMatchObject({ ok: false, failure: { code: 'invalid_answer' } })
		expect(result.current.options).toBeNull()
		expect(result.current.loading).toBe(false)

		next = () => jsonResponse(errorBody('not_granted'), 409)
		await act(async () => {
			outcome = await result.current.load()
		})
		expect(outcome).toMatchObject({ ok: false, failure: { status: 409, code: 'not_granted' } })
		expect(keysSent(OPTIONS)).toEqual([undefined, undefined, undefined])
	})
})

describe('hooks/usePhaseF polling', () => {
	let visibility: DocumentVisibilityState

	beforeEach(() => {
		vi.useFakeTimers()
		visibility = 'visible'
		vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
	})

	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})

	it('refreshes every 5 seconds while asked to poll and the page is visible', () => {
		const refresh = vi.fn()
		const { rerender, unmount } = renderHook(({ poll }) => usePackagesPolling(refresh, poll), { initialProps: { poll: true } })

		// Section 9 of the design note: every 5 seconds.
		expect(PACKAGES_POLL_MS).toBe(5000)
		vi.advanceTimersByTime(4999)
		expect(refresh).not.toHaveBeenCalled()
		vi.advanceTimersByTime(1)
		expect(refresh).toHaveBeenCalledTimes(1)
		vi.advanceTimersByTime(5000)
		expect(refresh).toHaveBeenCalledTimes(2)

		visibility = 'hidden'
		vi.advanceTimersByTime(PACKAGES_POLL_MS * 3)
		expect(refresh).toHaveBeenCalledTimes(2)

		visibility = 'visible'
		rerender({ poll: false })
		vi.advanceTimersByTime(PACKAGES_POLL_MS * 3)
		expect(refresh).toHaveBeenCalledTimes(2)

		unmount()
	})

	it('refreshes when the window gets the focus back or the page becomes visible, polling or not', () => {
		const refresh = vi.fn()
		const { unmount } = renderHook(() => usePackagesPolling(refresh, false))

		window.dispatchEvent(new Event('focus'))
		expect(refresh).toHaveBeenCalledTimes(1)
		visibility = 'hidden'
		document.dispatchEvent(new Event('visibilitychange'))
		expect(refresh).toHaveBeenCalledTimes(1)
		visibility = 'visible'
		document.dispatchEvent(new Event('visibilitychange'))
		expect(refresh).toHaveBeenCalledTimes(2)

		unmount()
		window.dispatchEvent(new Event('focus'))
		vi.advanceTimersByTime(PACKAGES_POLL_MS * 2)
		expect(refresh).toHaveBeenCalledTimes(2)
	})
})
