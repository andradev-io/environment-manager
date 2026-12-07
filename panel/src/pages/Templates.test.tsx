import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { Templates } from './Templates'
import * as api from '../api/phasec'
import { useTemplates } from '../hooks/usePhaseC'

vi.mock('../api/phasec', () => ({
	putTemplate: vi.fn(),
	deleteTemplate: vi.fn(),
	pushTemplate: vi.fn(),
}))

vi.mock('../hooks/usePhaseC', () => ({
	useTemplates: vi.fn(),
}))

const templates = [{ name: 'dev-template', varNames: ['API_URL', 'DB_HOST'] }]

describe('Templates', () => {
	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	function mockUseTemplates(overrides: Partial<ReturnType<typeof useTemplates>> = {}) {
		vi.mocked(useTemplates).mockReturnValue({
			templates,
			loading: false,
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	it('lists templates with variable names only', () => {
		mockUseTemplates()
		render(<Templates />)

		expect(screen.getByText('dev-template')).toBeInTheDocument()
		expect(screen.getByText('API_URL')).toBeInTheDocument()
		expect(screen.getByText('DB_HOST')).toBeInTheDocument()
	})

	it('creates a template: PUT then form cleared and refreshed from the server', async () => {
		const refresh = vi.fn()
		mockUseTemplates({ refresh })
		vi.mocked(api.putTemplate).mockResolvedValueOnce({ ok: true })

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /new template/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'dev-template' } })
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.change(screen.getByLabelText('Value'), { target: { value: 's3cret' } })
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(vi.mocked(api.putTemplate)).toHaveBeenCalledWith('dev-template', { API_URL: 's3cret' })
		})
		await waitFor(() => {
			expect(refresh).toHaveBeenCalledTimes(1)
		})
		// The form is cleared: dialog closed, the typed value is nowhere on the page.
		expect(screen.queryByLabelText('Name')).not.toBeInTheDocument()
		expect(screen.queryByDisplayValue('s3cret')).not.toBeInTheDocument()
		expect(screen.getByText(/never shown again/)).toBeInTheDocument()
	})

	it('edits a template keeping the name and starting values empty', async () => {
		mockUseTemplates()
		vi.mocked(api.putTemplate).mockResolvedValueOnce({ ok: true })

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))

		const nameField = screen.getByLabelText('Name') as HTMLInputElement
		expect(nameField.value).toBe('dev-template')
		expect(nameField).toBeDisabled()
		// The edit dialog seeds one row per stored variable NAME (values are
		// never echoed back), so there are two variable/value pairs here.
		const varFields = screen.getAllByLabelText('Variable') as HTMLInputElement[]
		expect(varFields.map((f) => f.value)).toEqual(['API_URL', 'DB_HOST'])
		const valueFields = screen.getAllByLabelText('Value') as HTMLInputElement[]
		expect(valueFields.every((f) => f.value === '')).toBe(true)
		// The edit dialog notes that a variable left without a value is removed
		// on save (values are never echoed back, so empty must not mean "keep").
		expect(screen.getByText(/removed when you save/)).toBeInTheDocument()

		fireEvent.change(valueFields[0], { target: { value: 'new-secret' } })
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		// PUT replaces the whole var set: the retyped value goes in, and the row
		// left empty is excluded (a silent '' would overwrite the stored value).
		await waitFor(() => {
			expect(vi.mocked(api.putTemplate)).toHaveBeenCalledWith('dev-template', {
				API_URL: 'new-secret',
			})
		})
	})

	it('deletes a template after confirmation', async () => {
		mockUseTemplates()
		const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
		vi.mocked(api.deleteTemplate).mockResolvedValueOnce({ ok: true })

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /delete/i }))

		expect(confirmSpy).toHaveBeenCalledWith(expect.stringContaining('dev-template'))
		await waitFor(() => {
			expect(vi.mocked(api.deleteTemplate)).toHaveBeenCalledWith('dev-template')
		})
	})

	it('does not delete when the confirmation is dismissed', async () => {
		mockUseTemplates()
		vi.spyOn(window, 'confirm').mockReturnValue(false)

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /delete/i }))

		expect(vi.mocked(api.deleteTemplate)).not.toHaveBeenCalled()
	})

	it('pushes to tags and renders per-machine results', async () => {
		mockUseTemplates()
		vi.mocked(api.pushTemplate).mockResolvedValueOnce({
			results: [
				{ machine: 'laptop', ok: true },
				{ machine: 'desktop', ok: false, error: 'agent offline', code: 'offline' },
				{ machine: 'old-box', ok: false, skipped: true, reason: 'offline' },
			],
		})

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /push to tags/i }))
		fireEvent.change(screen.getByLabelText('Tags (comma separated)'), { target: { value: 'work, linux' } })
		fireEvent.click(screen.getByRole('button', { name: /^push$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.pushTemplate)).toHaveBeenCalledWith(['work', 'linux'], 'dev-template')
		})
		await waitFor(() => {
			expect(screen.getByText('laptop: ok')).toBeInTheDocument()
		})
		expect(screen.getByText(/desktop: error/)).toBeInTheDocument()
		expect(screen.getByText(/old-box: skipped/)).toBeInTheDocument()
	})
})
