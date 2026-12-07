import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { SetVariableDialog } from './SetVariableDialog'
import * as client from '../../api/client'

vi.mock('../../api/client', () => ({
	setProfileVariable: vi.fn(),
}))

describe('SetVariableDialog', () => {
	const defaultProps = {
		open: true,
		profile: 'dev',
		machine: 'laptop',
		onClose: vi.fn(),
		onApplied: vi.fn(),
	}

	beforeEach(() => {
		vi.clearAllMocks()
	})

	it('renders variable and value inputs when open', () => {
		render(<SetVariableDialog {...defaultProps} />)
		expect(screen.getByLabelText('Variable')).toBeInTheDocument()
		expect(screen.getByLabelText('Value')).toBeInTheDocument()
	})

	it('disables apply until a variable name is entered', () => {
		render(<SetVariableDialog {...defaultProps} />)
		expect(screen.getByRole('button', { name: /apply/i })).toBeDisabled()
	})

	it('calls setProfileVariable with the entered variable and value', async () => {
		vi.mocked(client.setProfileVariable).mockResolvedValueOnce({ ok: true })

		render(<SetVariableDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.change(screen.getByLabelText('Value'), { target: { value: 'https://api.local' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		await waitFor(() => {
			expect(vi.mocked(client.setProfileVariable)).toHaveBeenCalledWith(
				'dev', 'laptop', 'API_URL', 'https://api.local', expect.anything(),
			)
		})
		await waitFor(() => {
			expect(defaultProps.onApplied).toHaveBeenCalledTimes(1)
		})
	})

	it('shows the server error on failure and does not notify', async () => {
		vi.mocked(client.setProfileVariable).mockRejectedValueOnce(new Error('agent is offline'))

		render(<SetVariableDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		await waitFor(() => {
			expect(screen.getByRole('alert')).toHaveTextContent('agent is offline')
		})
		expect(defaultProps.onApplied).not.toHaveBeenCalled()
	})

	it('calls onClose when cancel clicked', () => {
		render(<SetVariableDialog {...defaultProps} />)
		fireEvent.click(screen.getByRole('button', { name: /cancel/i }))
		expect(defaultProps.onClose).toHaveBeenCalled()
	})
})
