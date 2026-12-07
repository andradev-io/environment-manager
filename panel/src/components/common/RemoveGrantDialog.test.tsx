import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { RemoveGrantDialog } from './RemoveGrantDialog'
import * as client from '../../api/client'

vi.mock('../../api/client', () => ({
	removeGrant: vi.fn(),
}))

describe('RemoveGrantDialog', () => {
	const defaultProps = {
		open: true,
		machine: 'laptop',
		cap: 'hosts',
		onClose: vi.fn(),
		onRemoved: vi.fn(),
	}

	beforeEach(() => {
		vi.clearAllMocks()
	})

	it('renders the TOTP field and warning when open', () => {
		render(<RemoveGrantDialog {...defaultProps} />)
		expect(screen.getByLabelText('TOTP Code')).toBeInTheDocument()
		expect(screen.getByText(/reduces what the parent may do/)).toBeInTheDocument()
	})

	it('disables the remove button until a 6-digit TOTP code is entered', () => {
		render(<RemoveGrantDialog {...defaultProps} />)
		const button = screen.getByRole('button', { name: /remove grant/i })
		expect(button).toBeDisabled()
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '12345' } })
		expect(button).toBeDisabled()
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		expect(button).toBeEnabled()
	})

	it('keeps only digits and caps the TOTP field at 6', () => {
		render(<RemoveGrantDialog {...defaultProps} />)
		const field = screen.getByLabelText('TOTP Code')
		fireEvent.change(field, { target: { value: '12ab34cd5678' } })
		expect(field).toHaveValue('123456')
	})

	it('calls removeGrant with the machine, cap and code, then notifies', async () => {
		vi.mocked(client.removeGrant).mockResolvedValueOnce({ ok: true })

		render(<RemoveGrantDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /remove grant/i }))

		await waitFor(() => {
			expect(vi.mocked(client.removeGrant)).toHaveBeenCalledWith('laptop', 'hosts', '123456')
		})
		await waitFor(() => {
			expect(defaultProps.onRemoved).toHaveBeenCalledTimes(1)
			expect(defaultProps.onClose).toHaveBeenCalled()
		})
	})

	it('shows the server error on failure and does not notify', async () => {
		vi.mocked(client.removeGrant).mockRejectedValueOnce(new Error('invalid TOTP code'))

		render(<RemoveGrantDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /remove grant/i }))

		await waitFor(() => {
			expect(screen.getByText(/invalid TOTP code/)).toBeInTheDocument()
		})
		expect(defaultProps.onRemoved).not.toHaveBeenCalled()
	})

	it('calls onClose when cancel clicked', () => {
		render(<RemoveGrantDialog {...defaultProps} />)
		fireEvent.click(screen.getByRole('button', { name: /cancel/i }))
		expect(defaultProps.onClose).toHaveBeenCalled()
	})
})
