import { describe, it, expect } from 'vitest'
import { canSendAgain, groupDeliveries } from './deliveries'
import type { Delivery } from './phaseD'

// Attempt records exactly as GET .../deliveries lists them: newest first,
// one record per attempt, every attempt of a delivery sharing its id, and
// optional fields left out when empty (omitempty). An attempt's error is the
// hub's short reason ("HTTP 503", "connection refused"), never the raw
// transport error.
const attempts: Delivery[] = [
	{ id: 'dl-cccccccccccc', subscription: 'sub-1', event: 'hosts.changed', attempt: 2, status: 'pending', httpStatus: 503, nextRetryAt: '2026-12-06T09:12:20Z', ts: '2026-12-06T09:12:00Z', error: 'HTTP 503' },
	{ id: 'dl-cccccccccccc', subscription: 'sub-1', event: 'hosts.changed', attempt: 1, status: 'pending', nextRetryAt: '2026-12-06T09:11:10Z', ts: '2026-12-06T09:11:00Z', error: 'connection refused' },
	{ id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 3, status: 'delivered', httpStatus: 204, ts: '2026-12-06T09:05:00Z' },
	{ id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 2, status: 'pending', httpStatus: 500, nextRetryAt: '2026-12-06T09:05:00Z', ts: '2026-12-06T09:04:40Z', error: 'HTTP 500' },
	{ id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 1, status: 'pending', httpStatus: 500, nextRetryAt: '2026-12-06T09:04:40Z', ts: '2026-12-06T09:04:30Z', error: 'HTTP 500' },
	{ id: 'dl-aaaaaaaaaaaa', subscription: 'sub-1', event: 'machine.online', attempt: 1, status: 'failed', httpStatus: 500, ts: '2026-12-06T09:00:00Z', error: 'HTTP 500', resendOf: 'dl-999999999999' },
]

describe('groupDeliveries', () => {
	it('folds the attempt records into one row per delivery id, newest delivery first', () => {
		const summaries = groupDeliveries(attempts)

		expect(summaries.map((s) => s.id)).toEqual(['dl-cccccccccccc', 'dl-bbbbbbbbbbbb', 'dl-aaaaaaaaaaaa'])
	})

	it('takes the state from the latest attempt and counts the attempts', () => {
		const [pending, delivered, failed] = groupDeliveries(attempts)

		expect(delivered).toMatchObject({ status: 'delivered', httpStatus: 204, attempts: 3, ts: '2026-12-06T09:05:00Z' })
		// A delivered delivery shows no retry time, but still says why an
		// earlier attempt failed.
		expect(delivered.nextRetryAt).toBeUndefined()
		expect(delivered.lastError).toBe('HTTP 500')

		expect(pending).toMatchObject({ status: 'pending', attempts: 2, nextRetryAt: '2026-12-06T09:12:20Z', lastError: 'HTTP 503' })
		expect(failed).toMatchObject({ status: 'failed', attempts: 1, lastError: 'HTTP 500', resendOf: 'dl-999999999999' })
	})

	it('does not depend on the order the records arrive in', () => {
		const shuffled = [attempts[4], attempts[0], attempts[2], attempts[5], attempts[1], attempts[3]]

		expect(groupDeliveries(shuffled)).toEqual(groupDeliveries(attempts))
	})

	it('returns nothing for no records', () => {
		expect(groupDeliveries([])).toEqual([])
	})
})

describe('canSendAgain', () => {
	it('offers Send again for a finished delivery only, never for one still retrying', () => {
		const byId = Object.fromEntries(groupDeliveries(attempts).map((s) => [s.id, s]))

		expect(canSendAgain(byId['dl-aaaaaaaaaaaa'])).toBe(true)
		expect(canSendAgain(byId['dl-bbbbbbbbbbbb'])).toBe(true)
		expect(canSendAgain(byId['dl-cccccccccccc'])).toBe(false)
	})

	it('refuses a status the panel does not know', () => {
		const [summary] = groupDeliveries([{ ...attempts[5], status: 'retrying' }])

		expect(canSendAgain(summary)).toBe(false)
	})
})
