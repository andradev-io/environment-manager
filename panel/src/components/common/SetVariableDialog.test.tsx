import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react'
import { SetVariableDialog } from './SetVariableDialog'
import * as client from '../../api/client'
import { ApiError } from '../../api/http'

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

	it('keeps the multi-line value field out of spell checkers, writing assistants and autofill', () => {
		render(<SetVariableDialog {...defaultProps} />)

		const value = screen.getByLabelText('Value')
		expect(value.tagName).toBe('TEXTAREA')
		expect(value).toHaveAttribute('spellcheck', 'false')
		expect(value).toHaveAttribute('autocomplete', 'off')
		expect(value).toHaveAttribute('autocorrect', 'off')
		expect(value).toHaveAttribute('autocapitalize', 'off')
		expect(value).toHaveAttribute('data-gramm', 'false')
		expect(value).toHaveAttribute('data-gramm_editor', 'false')
		expect(value).toHaveAttribute('data-enable-grammarly', 'false')
		// MUI sizes a multi-line field with a hidden copy of its text: that
		// copy is not spell-checked either.
		const copies = Array.from(screen.getByRole('dialog').querySelectorAll('textarea')).filter((area) => area !== value)
		expect(copies.length).toBeGreaterThan(0)
		for (const copy of copies) {
			expect(copy.closest('[spellcheck="false"]')).not.toBeNull()
		}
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

	it('tells onApplied which variable it wrote, as sent', async () => {
		vi.mocked(client.setProfileVariable).mockResolvedValueOnce({ ok: true })

		render(<SetVariableDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: '  API_URL ' } })
		fireEvent.change(screen.getByLabelText('Value'), { target: { value: 'https://api.local' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		await waitFor(() => {
			expect(defaultProps.onApplied).toHaveBeenCalledWith('API_URL')
		})
		expect(vi.mocked(client.setProfileVariable)).toHaveBeenCalledWith(
			'dev', 'laptop', 'API_URL', 'https://api.local', expect.anything(),
		)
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

	it('reports a successful attempt through onSettled as well as onApplied', async () => {
		vi.mocked(client.setProfileVariable).mockResolvedValueOnce({ ok: true })
		const onSettled = vi.fn()

		render(<SetVariableDialog {...defaultProps} onSettled={onSettled} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		await waitFor(() => {
			expect(onSettled).toHaveBeenCalledTimes(1)
		})
		await waitFor(() => {
			expect(defaultProps.onApplied).toHaveBeenCalledTimes(1)
		})
		// With the variable as sent and the outcome, after onApplied.
		expect(onSettled).toHaveBeenCalledWith('API_URL', true)
		expect(vi.mocked(defaultProps.onApplied).mock.invocationCallOrder[0]).toBeLessThan(onSettled.mock.invocationCallOrder[0])
	})

	it('reports a failed attempt through onSettled: the write may still have landed', async () => {
		vi.mocked(client.setProfileVariable).mockRejectedValueOnce(new ApiError(504, 'agent did not answer in time'))
		const onSettled = vi.fn()

		render(<SetVariableDialog {...defaultProps} onSettled={onSettled} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		await waitFor(() => {
			expect(screen.getByRole('alert')).toHaveTextContent('agent did not answer in time')
		})
		await waitFor(() => {
			expect(onSettled).toHaveBeenCalledTimes(1)
		})
		expect(onSettled).toHaveBeenCalledWith('API_URL', false)
		expect(defaultProps.onApplied).not.toHaveBeenCalled()
	})

	it('cannot be closed while the write runs: the hub relays it anyway, so the dialog waits for the answer', async () => {
		let answer: (response: { ok: boolean }) => void = () => {}
		vi.mocked(client.setProfileVariable).mockImplementationOnce(() => new Promise((resolve) => {
			answer = resolve
		}))
		const onSettled = vi.fn()

		render(<SetVariableDialog {...defaultProps} onSettled={onSettled} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		// Neither Cancel nor Escape stops the wait.
		expect(screen.getByRole('button', { name: /cancel/i })).toBeDisabled()
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(defaultProps.onClose).not.toHaveBeenCalled()
		expect(screen.getByRole('dialog')).toBeInTheDocument()

		// The answer arrives and is reported; then the dialog closes again.
		await act(async () => {
			answer({ ok: true })
		})
		expect(defaultProps.onApplied).toHaveBeenCalledWith('API_URL')
		expect(onSettled).toHaveBeenCalledTimes(1)
		expect(screen.getByRole('button', { name: /cancel/i })).toBeEnabled()
		fireEvent.click(screen.getByRole('button', { name: /cancel/i }))
		expect(defaultProps.onClose).toHaveBeenCalledTimes(1)
	})

	it('cannot be closed while a failing write runs either, and then shows its error', async () => {
		let fail: (err: Error) => void = () => {}
		vi.mocked(client.setProfileVariable).mockImplementationOnce(() => new Promise((_resolve, reject) => {
			fail = reject
		}))

		render(<SetVariableDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(defaultProps.onClose).not.toHaveBeenCalled()

		await act(async () => {
			fail(new ApiError(504, 'agent did not answer in time'))
		})
		expect(screen.getByRole('alert')).toHaveTextContent('agent did not answer in time')
		expect(screen.getByRole('button', { name: /cancel/i })).toBeEnabled()
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(defaultProps.onClose).toHaveBeenCalledTimes(1)
	})
})
