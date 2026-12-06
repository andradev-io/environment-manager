import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { RevealDialog } from './RevealDialog'
import * as client from '../../api/client'

vi.mock('../../api/client', () => ({
	revealValue: vi.fn(),
}))

describe('RevealDialog', () => {
	const defaultProps = {
		open: true,
		machine: 'laptop',
		variable: 'API_KEY',
		onClose: vi.fn(),
	}

	beforeEach(() => {
		vi.clearAllMocks()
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

	it('calls revealValue on submit and displays result', async () => {
		vi.mocked(client.revealValue).mockResolvedValueOnce({ value: 'secret-value' })

		render(<RevealDialog {...defaultProps} />)

		const input = screen.getByLabelText(/totp/i)
		fireEvent.change(input, { target: { value: '123456' } })

		const button = screen.getByRole('button', { name: /reveal/i })
		fireEvent.click(button)

		await waitFor(() => {
			expect(screen.getByText('secret-value')).toBeInTheDocument()
		})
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

	it('calls onClose when cancel clicked', () => {
		render(<RevealDialog {...defaultProps} />)
		const cancelButton = screen.getByRole('button', { name: /cancel/i })
		fireEvent.click(cancelButton)
		expect(defaultProps.onClose).toHaveBeenCalled()
	})
})