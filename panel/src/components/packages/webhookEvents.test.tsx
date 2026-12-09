import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { Webhooks } from '../../pages/Webhooks'
import { WEBHOOK_EVENTS } from '../../contentPhaseD'
import { callsTo, jsonResponse, routeFetch } from '../../test-utils/fetchRoutes'

// Phase F's four webhook events (internal/webhooks Events): the hub fires
// them from a machine's package request reports.
const PACKAGES_EVENTS = ['packages.requested', 'packages.approved', 'packages.finished', 'packages.failed']
const SUBSCRIPTIONS = '/api/v1/webhooks/subscriptions'

describe('Webhooks page: package request events', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('lists the four package events as live events, once each', () => {
		expect(WEBHOOK_EVENTS).toEqual(expect.arrayContaining(PACKAGES_EVENTS))
		expect(new Set(WEBHOOK_EVENTS).size).toBe(WEBHOOK_EVENTS.length)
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
