import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { Webhooks } from '../../pages/Webhooks'
import { WEBHOOK_EVENTS } from '../../contentPhaseD'
import contentPhaseDSource from '../../contentPhaseD.ts?raw'
import { callsTo, jsonResponse, routeFetch } from '../../test-utils/fetchRoutes'

// Phase F's four webhook events (internal/webhooks Events): the hub fires
// them from the package request reports of a machine.
const PACKAGES_EVENTS = ['packages.requested', 'packages.approved', 'packages.finished', 'packages.failed']
const SUBSCRIPTIONS = '/api/v1/webhooks/subscriptions'

// goCheckReads reads WEBHOOK_EVENTS from the source text the way the Go test
// TestPanelOffersTheEmittedEvents (internal/webhooks/reserved_test.go) does:
// the text between `export const WEBHOOK_EVENTS = [` and `] as const`, then
// every single-quoted string in it.
function goCheckReads(source: string): string[] | null {
	const block = /export const WEBHOOK_EVENTS = \[([\s\S]*?)\] as const/.exec(source)
	return block ? Array.from(block[1].matchAll(/'([^']*)'/g), (m) => m[1]) : null
}

describe('Webhooks page: package request events', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('lists the four package events as live events, once each, last as in the Events of the hub', () => {
		expect(new Set(WEBHOOK_EVENTS).size).toBe(WEBHOOK_EVENTS.length)
		expect(WEBHOOK_EVENTS.slice(-PACKAGES_EVENTS.length)).toEqual(PACKAGES_EVENTS)
	})

	it('keeps the list readable by the Go check of the panel events: nothing but the events between its brackets', () => {
		expect(goCheckReads(contentPhaseDSource)).toEqual([...WEBHOOK_EVENTS])
		// The check itself catches a comment with a quote inside the list.
		const broken = contentPhaseDSource.replace("'dotfiles.changed',", "'dotfiles.changed',\n  // a machine's reports\n")
		expect(goCheckReads(broken)).not.toEqual([...WEBHOOK_EVENTS])
	})

	it('offers each package event in the new subscription dialog and subscribes to the chosen ones', async () => {
		routeFetch({
			[`GET ${SUBSCRIPTIONS}`]: () => jsonResponse({ subscriptions: [] }),
			[`POST ${SUBSCRIPTIONS}`]: () => jsonResponse({
				subscription: { id: 'sub-9', name: 'packages-hook', url: 'https://ci.example.com/hook', events: PACKAGES_EVENTS, createdAt: '2026-12-09T09:00:00Z', hasSecret: true },
				secret: 'f'.repeat(64),
			}, 201),
		})
		render(<Webhooks />)

		fireEvent.click(await screen.findByRole('button', { name: 'New subscription' }))
		const dialog = screen.getByRole('dialog')
		for (const event of PACKAGES_EVENTS) {
			const box = within(dialog).getByRole('checkbox', { name: event })
			expect(box, event).toBeEnabled()
			expect(box, event).not.toBeChecked()
		}

		fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'packages-hook' } })
		fireEvent.change(within(dialog).getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		fireEvent.click(within(dialog).getByRole('checkbox', { name: 'machine.online' }))
		for (const event of PACKAGES_EVENTS) {
			fireEvent.click(within(dialog).getByRole('checkbox', { name: event }))
		}
		fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

		await waitFor(() => {
			expect(callsTo(`POST ${SUBSCRIPTIONS}`)).toHaveLength(1)
		})
		expect(callsTo(`POST ${SUBSCRIPTIONS}`)[0]).toEqual({ name: 'packages-hook', url: 'https://ci.example.com/hook', events: PACKAGES_EVENTS })
	})
})
