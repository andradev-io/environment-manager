import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { Webhooks } from './Webhooks'
import * as api from '../api/phaseD'
import type { CreateSubscriptionResponse, Subscription, Delivery, ResendResponse } from '../api/phaseD'
import { ApiError } from '../api/http'
import { useSubscriptions, useDeliveries } from '../hooks/usePhaseD'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

vi.mock('../api/phaseD', () => ({
	createSubscription: vi.fn(),
	deleteSubscription: vi.fn(),
	resendDelivery: vi.fn(),
}))

vi.mock('../hooks/usePhaseD', () => ({
	useSubscriptions: vi.fn(),
	useDeliveries: vi.fn(),
}))

const subscriptions: Subscription[] = [
	{
		id: 'sub-1',
		name: 'ci-hook',
		url: 'https://ci.example.com/hook',
		events: ['machine.online', 'profile.changed'],
		createdAt: '2026-12-01T10:00:00Z',
		hasSecret: true,
	},
]

// Shaped exactly like GET .../deliveries: one record per ATTEMPT, newest
// first, every attempt of a delivery sharing its id, the statuses
// delivered/pending/failed, and empty optional fields left out.
const deliveries: Delivery[] = [
	{ id: 'dl-cccccccccccc', subscription: 'sub-1', event: 'hosts.changed', attempt: 1, status: 'pending', httpStatus: 503, nextRetryAt: '2026-12-06T09:20:10Z', ts: '2026-12-06T09:20:00Z', error: 'HTTP 503' },
	{ id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 3, status: 'failed', httpStatus: 500, ts: '2026-12-06T09:10:00Z', error: 'HTTP 500' },
	{ id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 2, status: 'pending', httpStatus: 500, nextRetryAt: '2026-12-06T09:10:00Z', ts: '2026-12-06T09:09:40Z', error: 'HTTP 500' },
	{ id: 'dl-bbbbbbbbbbbb', subscription: 'sub-1', event: 'profile.changed', attempt: 1, status: 'pending', httpStatus: 500, nextRetryAt: '2026-12-06T09:09:40Z', ts: '2026-12-06T09:09:30Z', error: 'HTTP 500' },
	{ id: 'dl-aaaaaaaaaaaa', subscription: 'sub-1', event: 'machine.online', attempt: 1, status: 'delivered', httpStatus: 200, ts: '2026-12-06T09:00:00Z' },
]

describe('Webhooks', () => {
	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	function mockUseSubscriptions(overrides: Partial<ReturnType<typeof useSubscriptions>> = {}) {
		vi.mocked(useSubscriptions).mockReturnValue({
			subscriptions,
			loading: false,
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	function mockUseDeliveries(overrides: Partial<ReturnType<typeof useDeliveries>> = {}) {
		vi.mocked(useDeliveries).mockReturnValue({
			deliveries,
			loading: false,
			fetching: false,
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	function openDeliveries(): HTMLElement {
		fireEvent.click(screen.getByRole('button', { name: /deliveries/i }))
		return screen.getByRole('dialog')
	}

	// rowOf returns the delivery table row that shows the given event.
	function rowOf(dialog: HTMLElement, event: string): HTMLElement {
		const row = within(dialog).getAllByRole('row').find((r) => within(r).queryByText(event) !== null)
		if (!row) {
			throw new Error(`no row for ${event}`)
		}
		return row
	}

	it('lists subscriptions with url and event chips', () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		render(<Webhooks />)

		expect(screen.getByText('ci-hook')).toBeInTheDocument()
		expect(screen.getByText('https://ci.example.com/hook')).toBeInTheDocument()
		expect(screen.getByText('machine.online')).toBeInTheDocument()
		expect(screen.getByText('profile.changed')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('creates a subscription: POST with name, url and selected events', async () => {
		const refresh = vi.fn()
		mockUseSubscriptions({ refresh })
		mockUseDeliveries()
		vi.mocked(api.createSubscription).mockResolvedValueOnce({
			subscription: subscriptions[0],
			secret: 'whsec_abc123',
		})

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci-hook' } })
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		fireEvent.click(screen.getByRole('checkbox', { name: 'hosts.changed' }))
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.createSubscription)).toHaveBeenCalledWith({
				name: 'ci-hook',
				url: 'https://ci.example.com/hook',
				events: ['machine.online', 'hosts.changed'],
			})
		})
		expect(refresh).toHaveBeenCalledTimes(1)
	})

	it('offers the dotfiles.changed event and subscribes to it', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.createSubscription).mockResolvedValueOnce({ subscription: subscriptions[0], secret: 'whsec_dotfiles' })

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'dotfiles-hook' } })
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/dotfiles' } })
		// machine.online is ticked by default: leave only dotfiles.changed.
		fireEvent.click(screen.getByRole('checkbox', { name: 'machine.online' }))
		fireEvent.click(screen.getByRole('checkbox', { name: 'dotfiles.changed' }))
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.createSubscription)).toHaveBeenCalledWith({
				name: 'dotfiles-hook',
				url: 'https://ci.example.com/dotfiles',
				events: ['dotfiles.changed'],
			})
		})
	})

	it('refuses a name outside the hub rule (D8)', () => {
		mockUseSubscriptions()
		mockUseDeliveries()

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		const save = screen.getByRole('button', { name: /^create$/i })

		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci hook' } })
		expect(save).toBeDisabled()
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'x'.repeat(65) } })
		expect(save).toBeDisabled()
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci-hook' } })
		expect(save).toBeEnabled()
	})

	it('shows a refused create in the dialog', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.createSubscription).mockRejectedValueOnce(new ApiError(409, 'webhooks: a subscription with this name already exists: "ci-hook"'))

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci-hook' } })
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(screen.getByText('Subscription creation failed: webhooks: a subscription with this name already exists: "ci-hook"')).toBeInTheDocument()
		})
		expect(screen.getByRole('dialog')).toBeInTheDocument()
	})

	it('shows the signing secret once with copy button and clears it on close', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.createSubscription).mockResolvedValueOnce({
			subscription: subscriptions[0],
			secret: 'whsec_abc123',
		})
		const clipboard = vi.fn().mockResolvedValue(undefined)
		Object.defineProperty(navigator, 'clipboard', { value: { writeText: clipboard }, configurable: true })

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci-hook' } })
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(screen.getByText('whsec_abc123')).toBeInTheDocument()
		})
		expect(screen.getByText(/never again/i)).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: /copy/i }))
		await waitFor(() => {
			expect(clipboard).toHaveBeenCalledWith('whsec_abc123')
		})

		// The only way out says that it closes: there is nothing to apply.
		const dialog = screen.getByRole('dialog')
		expect(within(dialog).queryByRole('button', { name: /apply/i })).not.toBeInTheDocument()
		fireEvent.click(within(dialog).getByRole('button', { name: 'Done, I have copied it' }))
		expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		expect(screen.queryByText('whsec_abc123')).not.toBeInTheDocument()
	})

	it('keeps the secret dialog open while creating and when the list refresh fails', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		let resolveCreate: (value: CreateSubscriptionResponse) => void = () => {}
		vi.mocked(api.createSubscription).mockReturnValueOnce(new Promise<CreateSubscriptionResponse>((resolve) => {
			resolveCreate = resolve
		}))

		const { rerender } = render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci-hook' } })
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(screen.getByRole('dialog')).toBeInTheDocument()

		await act(async () => {
			resolveCreate({ subscription: subscriptions[0], secret: 'whsec_inflight' })
		})
		expect(screen.getByText('whsec_inflight')).toBeInTheDocument()

		// The follow-up refresh fails (the hub answers a storage fault as 500
		// "internal error").
		mockUseSubscriptions({ subscriptions: [], error: 'internal error' })
		rerender(<Webhooks />)
		expect(screen.getByText('internal error')).toBeInTheDocument()
		expect(screen.getByText('whsec_inflight')).toBeInTheDocument()
	})

	it('deletes a subscription through ConfirmDialog', async () => {
		const refresh = vi.fn()
		mockUseSubscriptions({ refresh })
		mockUseDeliveries()
		vi.mocked(api.deleteSubscription).mockResolvedValueOnce({ ok: true })

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /delete/i }))

		expect(screen.getByText(/Delete subscription ci-hook\?/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: /^delete$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.deleteSubscription)).toHaveBeenCalledWith('sub-1')
		})
		await waitFor(() => {
			expect(refresh).toHaveBeenCalledTimes(1)
		})
	})

	it('names each subscription\'s Deliveries and Delete buttons after the subscription, keeping the visible text', async () => {
		const deployHook: Subscription = {
			id: 'sub-2',
			name: 'deploy-hook',
			url: 'https://deploy.example.com/hook',
			events: ['hosts.changed'],
			createdAt: '2026-12-02T10:00:00Z',
			hasSecret: true,
		}
		mockUseSubscriptions({ subscriptions: [...subscriptions, deployHook] })
		mockUseDeliveries()

		render(<Webhooks />)

		for (const name of ['ci-hook', 'deploy-hook']) {
			expect(screen.getByRole('button', { name: `Deliveries for ${name}` })).toHaveTextContent(/^Deliveries$/)
			expect(screen.getByRole('button', { name: `Delete subscription ${name}` })).toHaveTextContent(/^Delete$/)
		}

		// Each button acts on its own subscription.
		fireEvent.click(screen.getByRole('button', { name: 'Deliveries for deploy-hook' }))
		expect(screen.getByRole('dialog', { name: 'Deliveries for deploy-hook' })).toBeInTheDocument()
		expect(vi.mocked(useDeliveries)).toHaveBeenLastCalledWith('sub-2')
		fireEvent.click(screen.getByRole('button', { name: 'Close' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Delete subscription deploy-hook' }))
		expect(screen.getByText(/Delete subscription deploy-hook\?/)).toBeInTheDocument()
		vi.mocked(api.deleteSubscription).mockResolvedValueOnce({ ok: true })
		fireEvent.click(screen.getByRole('button', { name: /^delete$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.deleteSubscription)).toHaveBeenCalledWith('sub-2')
		})
	})

	it('shows one row per delivery (not per attempt) with unique keys', () => {
		const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
		mockUseSubscriptions()
		mockUseDeliveries()
		render(<Webhooks />)

		const dialog = openDeliveries()
		expect(within(dialog).getByText(/Deliveries for ci-hook/)).toBeInTheDocument()
		// Header row plus one row per delivery id: five attempt records, three deliveries.
		expect(within(dialog).getAllByRole('row')).toHaveLength(4)
		const duplicateKeyWarnings = consoleError.mock.calls.filter((call) => call.some((arg) => String(arg).includes('same key')))
		expect(duplicateKeyWarnings).toEqual([])

		// The failed delivery: three attempts, its latest status and error.
		const failed = rowOf(dialog, 'profile.changed')
		expect(within(failed).getByText('3')).toBeInTheDocument()
		expect(within(failed).getByText('failed')).toBeInTheDocument()
		expect(within(failed).getByText('HTTP 500')).toBeInTheDocument()

		// The pending one shows when it is tried next.
		const pending = rowOf(dialog, 'hosts.changed')
		expect(within(pending).getByText('pending')).toBeInTheDocument()
		expect(within(pending).getByText(/next attempt/)).toBeInTheDocument()

		expect(within(rowOf(dialog, 'machine.online')).getByText('delivered')).toBeInTheDocument()
	})

	it('offers Send again for finished deliveries only, never for one still retrying', () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		render(<Webhooks />)

		const dialog = openDeliveries()
		expect(within(dialog).getAllByRole('button', { name: /send again/i })).toHaveLength(2)
		expect(within(rowOf(dialog, 'profile.changed')).getByRole('button', { name: /send again/i })).toBeInTheDocument()
		expect(within(rowOf(dialog, 'machine.online')).getByRole('button', { name: /send again/i })).toBeInTheDocument()
		expect(within(rowOf(dialog, 'hosts.changed')).queryByRole('button', { name: /send again/i })).not.toBeInTheDocument()
	})

	it('names each Send again button after the delivery it sends, keeping the visible text', () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		render(<Webhooks />)

		const dialog = openDeliveries()
		const failed = within(dialog).getByRole('button', { name: 'Send again profile.changed delivery dl-bbbbbbbbbbbb' })
		const delivered = within(dialog).getByRole('button', { name: 'Send again machine.online delivery dl-aaaaaaaaaaaa' })
		expect(rowOf(dialog, 'profile.changed')).toContainElement(failed)
		expect(rowOf(dialog, 'machine.online')).toContainElement(delivered)
		expect(failed).toHaveTextContent(/^Send again$/)
		expect(delivered).toHaveTextContent(/^Send again$/)
	})

	it('Send again queues a new delivery, says so and reloads the list', async () => {
		const refresh = vi.fn()
		mockUseSubscriptions()
		mockUseDeliveries({ refresh })
		vi.mocked(api.resendDelivery).mockResolvedValueOnce({ deliveryId: 'dl-dddddddddddd' })

		render(<Webhooks />)
		const dialog = openDeliveries()
		fireEvent.click(within(rowOf(dialog, 'profile.changed')).getByRole('button', { name: /send again/i }))

		await waitFor(() => {
			expect(vi.mocked(api.resendDelivery)).toHaveBeenCalledWith('dl-bbbbbbbbbbbb')
		})
		await waitFor(() => {
			expect(within(dialog).getByText(/Queued as a new delivery \(dl-dddddddddddd\)/)).toBeInTheDocument()
		})
		expect(refresh).toHaveBeenCalledTimes(1)
	})

	it('names the Send again notice\'s close button apart from the dialog\'s Close', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.resendDelivery).mockResolvedValueOnce({ deliveryId: 'dl-dddddddddddd' })

		render(<Webhooks />)
		const dialog = openDeliveries()
		expectUniqueControlNames()
		fireEvent.click(within(rowOf(dialog, 'profile.changed')).getByRole('button', { name: /send again/i }))
		expect(await within(dialog).findByText(/Queued as a new delivery/)).toBeInTheDocument()

		const closeNotice = within(dialog).getByRole('button', { name: 'Close send again notice' })
		expect(within(dialog).getByRole('button', { name: 'Close' })).toHaveTextContent(/^Close$/)
		expectUniqueControlNames()

		// The notice's button closes the notice only.
		fireEvent.click(closeNotice)
		expect(within(dialog).queryByText(/Queued as a new delivery/)).not.toBeInTheDocument()
		expect(screen.getByRole('dialog')).toBe(dialog)
	})

	it('gives every control in its other dialogs a name of its own', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.createSubscription).mockResolvedValueOnce({ subscription: subscriptions[0], secret: 'whsec_names' })
		vi.mocked(api.deleteSubscription).mockRejectedValueOnce(new ApiError(404, 'webhooks: unknown subscription'))

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /new subscription/i }))
		expectUniqueControlNames()
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci-hook' } })
		fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://ci.example.com/hook' } })
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))
		expect(await screen.findByText('whsec_names')).toBeInTheDocument()
		expectUniqueControlNames()
		fireEvent.click(screen.getByRole('button', { name: 'Done, I have copied it' }))

		fireEvent.click(screen.getByRole('button', { name: 'Delete subscription ci-hook' }))
		expectUniqueControlNames()
		fireEvent.click(screen.getByRole('button', { name: /^delete$/i }))
		expect(await screen.findByText(/Subscription deletion failed/)).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('disables Send again while its request runs', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		let resolveResend: (value: ResendResponse) => void = () => {}
		vi.mocked(api.resendDelivery).mockReturnValueOnce(new Promise<ResendResponse>((resolve) => {
			resolveResend = resolve
		}))

		render(<Webhooks />)
		const dialog = openDeliveries()
		const button = within(rowOf(dialog, 'profile.changed')).getByRole('button', { name: /send again/i })
		fireEvent.click(button)

		expect(button).toBeDisabled()
		fireEvent.click(button)
		expect(vi.mocked(api.resendDelivery)).toHaveBeenCalledTimes(1)

		await act(async () => {
			resolveResend({ deliveryId: 'dl-eeeeeeeeeeee' })
		})
		expect(button).toBeEnabled()
	})

	it('surfaces Send again errors as failures', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.resendDelivery).mockRejectedValueOnce(new ApiError(503, 'webhook delivery is not running'))

		render(<Webhooks />)
		const dialog = openDeliveries()
		fireEvent.click(within(rowOf(dialog, 'profile.changed')).getByRole('button', { name: /send again/i }))

		await waitFor(() => {
			expect(screen.getByText(/Send again failed: webhook delivery is not running/)).toBeInTheDocument()
		})
		expect(screen.queryByText(/Queued as a new delivery/)).not.toBeInTheDocument()
	})
})
