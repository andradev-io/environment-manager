import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react'
import { RevealDialog } from './RevealDialog'
import * as client from '../../api/client'

vi.mock('../../api/client', () => ({
	revealValue: vi.fn(),
}))

describe('RevealDialog', () => {
	const defaultProps = {
		open: true,
		profile: 'dev',
		machine: 'laptop',
		variable: 'API_KEY',
		visibleMs: 60_000,
		onClose: vi.fn(),
	}

	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	it('closes itself and drops the value visibleMs after the reveal', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true })
		vi.mocked(client.revealValue).mockResolvedValueOnce({ value: 'secret-value' })
		const onRevealed = vi.fn()
		render(<RevealDialog {...defaultProps} onRevealed={onRevealed} />)
		fireEvent.change(screen.getByLabelText(/totp/i), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /reveal/i }))
		expect(await screen.findByText('secret-value')).toBeInTheDocument()
		// The reveal's effects have run (the clock counts from there).
		await waitFor(() => {
			expect(onRevealed).toHaveBeenCalledWith('secret-value')
		})

		act(() => {
			vi.advanceTimersByTime(defaultProps.visibleMs - 1_000)
		})
		expect(screen.getByText('secret-value')).toBeInTheDocument()
		expect(defaultProps.onClose).not.toHaveBeenCalled()

		act(() => {
			vi.advanceTimersByTime(1_000)
		})
		// Gone even while the parent keeps the dialog open.
		expect(screen.queryByText('secret-value')).not.toBeInTheDocument()
		expect(defaultProps.onClose).toHaveBeenCalledTimes(1)
	})

	it('renders TOTP input when open', () => {
		render(<RevealDialog {...defaultProps} />)
		expect(screen.getByLabelText(/totp/i)).toBeInTheDocument()
	})

	it('disables reveal button until 6 digits entered', () => {
		render(<RevealDialog {...defaultProps} />)
		const button = screen.getByRole('button', { name: /reveal/i })
		expect(button).toBeDisabled()
	})

	it('enables reveal button with valid 6-digit code', () => {
		render(<RevealDialog {...defaultProps} />)
		const input = screen.getByLabelText(/totp/i)
		fireEvent.change(input, { target: { value: '123456' } })
		const button = screen.getByRole('button', { name: /reveal/i })
		expect(button).not.toBeDisabled()
	})

	it('calls revealValue with the profile name and displays result', async () => {
		vi.mocked(client.revealValue).mockResolvedValueOnce({ value: 'secret-value' })

		render(<RevealDialog {...defaultProps} />)

		const input = screen.getByLabelText(/totp/i)
		fireEvent.change(input, { target: { value: '123456' } })

		const button = screen.getByRole('button', { name: /reveal/i })
		fireEvent.click(button)

		await waitFor(() => {
			expect(screen.getByText('secret-value')).toBeInTheDocument()
		})
		expect(vi.mocked(client.revealValue)).toHaveBeenCalledWith(
			expect.objectContaining({ profile: 'dev', machine: 'laptop', variable: 'API_KEY', totpCode: '123456' }),
			expect.anything(),
		)
	})

	it('shows error on failed reveal', async () => {
		vi.mocked(client.revealValue).mockRejectedValueOnce(new Error('invalid TOTP code'))

		render(<RevealDialog {...defaultProps} />)

		const input = screen.getByLabelText(/totp/i)
		fireEvent.change(input, { target: { value: '000000' } })

		const button = screen.getByRole('button', { name: /reveal/i })
		fireEvent.click(button)

		await waitFor(() => {
			expect(screen.getByText(/invalid totp/i)).toBeInTheDocument()
		})
	})

	it('clears the spent code after a failed attempt', async () => {
		vi.mocked(client.revealValue).mockRejectedValueOnce(new Error('invalid TOTP code'))

		render(<RevealDialog {...defaultProps} />)
		const input = screen.getByLabelText(/totp/i)
		fireEvent.change(input, { target: { value: '000000' } })
		fireEvent.click(screen.getByRole('button', { name: /reveal/i }))

		await waitFor(() => {
			expect(screen.getByText(/invalid totp/i)).toBeInTheDocument()
		})
		expect(screen.getByLabelText(/totp/i)).toHaveValue('')
		expect(screen.getByRole('button', { name: /reveal/i })).toBeDisabled()
	})

	it('calls onClose when cancel clicked', () => {
		render(<RevealDialog {...defaultProps} />)
		const cancelButton = screen.getByRole('button', { name: /cancel/i })
		fireEvent.click(cancelButton)
		expect(defaultProps.onClose).toHaveBeenCalled()
	})

	it('notifies the parent once per revealed value, not on every render', async () => {
		const onRevealed = vi.fn()
		vi.mocked(client.revealValue).mockResolvedValueOnce({ value: 'secret-value' })

		const { rerender } = render(<RevealDialog {...defaultProps} onRevealed={onRevealed} />)

		const input = screen.getByLabelText(/totp/i)
		fireEvent.change(input, { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /reveal/i }))

		await waitFor(() => {
			expect(onRevealed).toHaveBeenCalledTimes(1)
		})

		// A parent re-render (StrictMode or state update) must not re-notify.
		rerender(<RevealDialog {...defaultProps} onRevealed={onRevealed} />)
		await waitFor(() => {
			expect(onRevealed).toHaveBeenCalledTimes(1)
		})
	})
})