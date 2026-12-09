import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react'
import { TagsEditor } from './TagsEditor'
import * as api from '../../api/phasec'

vi.mock('../../api/phasec', () => ({
	setTags: vi.fn(),
}))

describe('TagsEditor', () => {
	const defaultProps = {
		open: true,
		machine: 'laptop',
		initialTags: ['work', 'linux'],
		onClose: vi.fn(),
		onSaved: vi.fn(),
	}

	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('shows the machine tags as chips when opened', () => {
		render(<TagsEditor {...defaultProps} />)
		expect(screen.getByText('Tags for laptop')).toBeInTheDocument()
		expect(screen.getByText('work')).toBeInTheDocument()
		expect(screen.getByText('linux')).toBeInTheDocument()
	})

	it('adds a tag and calls setTags with the full set on save', async () => {
		vi.mocked(api.setTags).mockResolvedValueOnce({ ok: true })

		render(<TagsEditor {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('New tag'), { target: { value: 'prod' } })
		fireEvent.click(screen.getByRole('button', { name: /add/i }))
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(vi.mocked(api.setTags)).toHaveBeenCalledWith('laptop', ['work', 'linux', 'prod'])
		})
		await waitFor(() => {
			expect(defaultProps.onSaved).toHaveBeenCalledTimes(1)
		})
	})

	it('surfaces the server error and does not notify on failure', async () => {
		vi.mocked(api.setTags).mockRejectedValueOnce(
			new Error("invalid tag name (use letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 characters)"),
		)

		render(<TagsEditor {...defaultProps} />)
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(screen.getByText(/invalid tag name/)).toBeInTheDocument()
		})
		expect(defaultProps.onSaved).not.toHaveBeenCalled()
	})

	it('cannot be closed while a save runs, and tells the page once it is saved', async () => {
		let answer: (value: { ok: boolean }) => void = () => {}
		vi.mocked(api.setTags).mockImplementationOnce(() => new Promise((resolve) => {
			answer = resolve
		}))

		render(<TagsEditor {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('New tag'), { target: { value: 'gpu' } })
		fireEvent.click(screen.getByRole('button', { name: 'Add' }))
		fireEvent.click(screen.getByRole('button', { name: 'Save' }))

		// Neither Cancel nor Escape closes the editor while the hub saves.
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(defaultProps.onClose).not.toHaveBeenCalled()

		await act(async () => {
			answer({ ok: true })
		})
		expect(vi.mocked(api.setTags)).toHaveBeenCalledWith('laptop', ['work', 'linux', 'gpu'])
		expect(defaultProps.onSaved).toHaveBeenCalledTimes(1)
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
		fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
		expect(defaultProps.onClose).toHaveBeenCalledTimes(1)
	})

	it('cannot be closed while a failing save runs either, and then shows its error', async () => {
		let fail: (reason: Error) => void = () => {}
		vi.mocked(api.setTags).mockImplementationOnce(() => new Promise((_, reject) => {
			fail = reject
		}))

		render(<TagsEditor {...defaultProps} />)
		fireEvent.click(screen.getByRole('button', { name: 'Save' }))
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(defaultProps.onClose).not.toHaveBeenCalled()

		await act(async () => {
			fail(new Error('internal error'))
		})
		expect(screen.getByText('internal error')).toBeInTheDocument()
		expect(defaultProps.onSaved).not.toHaveBeenCalled()
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
	})
})
