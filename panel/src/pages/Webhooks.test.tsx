import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { Webhooks } from './Webhooks'
import * as api from '../api/phaseD'
import type { Subscription, Delivery } from '../api/phaseD'
import { useSubscriptions, useDeliveries } from '../hooks/usePhaseD'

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

const deliveries: Delivery[] = [
	{
		id: 'd-1',
		subscription: 'sub-1',
		event: 'machine.online',
		attempt: 1,
		status: 'delivered',
		httpStatus: 200,
		nextRetryAt: '',
		ts: '2026-12-06T09:00:00Z',
	},
	{
		id: 'd-2',
		subscription: 'sub-1',
		event: 'profile.changed',
		attempt: 3,
		status: 'retrying',
		httpStatus: 500,
		nextRetryAt: '2026-12-06T09:05:00Z',
		ts: '2026-12-06T09:00:10Z',
	},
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
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	it('lists subscriptions with url and event chips', () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		render(<Webhooks />)

		expect(screen.getByText('ci-hook')).toBeInTheDocument()
		expect(screen.getByText('https://ci.example.com/hook')).toBeInTheDocument()
		expect(screen.getByText('machine.online')).toBeInTheDocument()
		expect(screen.getByText('profile.changed')).toBeInTheDocument()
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

		fireEvent.click(screen.getByRole('button', { name: /apply/i }))
		expect(screen.queryByText('whsec_abc123')).not.toBeInTheDocument()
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

	it('renders the delivery table rows and offers resend only for failed deliveries', () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /deliveries/i }))

		const dialog = screen.getByRole('dialog')
		expect(within(dialog).getByText(/Deliveries for ci-hook/)).toBeInTheDocument()
		// Event names also appear as chips on the subscription card behind the
		// dialog, so the delivery rows are asserted inside the dialog only.
		expect(within(dialog).getAllByText('machine.online').length).toBeGreaterThan(0)
		expect(within(dialog).getAllByText('profile.changed').length).toBeGreaterThan(0)
		expect(within(dialog).getByText('retrying')).toBeInTheDocument()
		// The delivered row has no resend button; the failed one does.
		const resendButtons = within(dialog).getAllByRole('button', { name: /resend/i })
		expect(resendButtons).toHaveLength(1)
	})

	it('resend calls the endpoint', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.resendDelivery).mockResolvedValueOnce({ ok: true, delivery: deliveries[1] })

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /deliveries/i }))
		fireEvent.click(screen.getByRole('button', { name: /resend/i }))

		await waitFor(() => {
			expect(vi.mocked(api.resendDelivery)).toHaveBeenCalledWith('d-2')
		})
	})

	it('surfaces resend errors', async () => {
		mockUseSubscriptions()
		mockUseDeliveries()
		vi.mocked(api.resendDelivery).mockRejectedValueOnce(new Error('boom'))

		render(<Webhooks />)
		fireEvent.click(screen.getByRole('button', { name: /deliveries/i }))
		fireEvent.click(screen.getByRole('button', { name: /resend/i }))

		await waitFor(() => {
			expect(screen.getByText(/Resend failed/)).toBeInTheDocument()
		})
	})
})
