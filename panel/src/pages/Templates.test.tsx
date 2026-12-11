import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react'
import { Templates } from './Templates'
import * as api from '../api/phasec'
import { ApiError } from '../api/http'
import { useTemplates } from '../hooks/usePhaseC'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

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
		expectUniqueControlNames()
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

		// A new template is created with ?create=1: it never overwrites.
		await waitFor(() => {
			expect(vi.mocked(api.putTemplate)).toHaveBeenCalledWith('dev-template', { API_URL: 's3cret' }, { create: true })
		})
		await waitFor(() => {
			expect(refresh).toHaveBeenCalledTimes(1)
		})
		// The form is cleared: dialog closed, the typed value is nowhere on the page.
		expect(screen.queryByLabelText('Name')).not.toBeInTheDocument()
		expect(screen.queryByDisplayValue('s3cret')).not.toBeInTheDocument()
		expect(screen.getByText(/never shown again/)).toBeInTheDocument()
	})

	it('shows the 409 when a new template takes an existing name, and keeps the dialog', async () => {
		const refresh = vi.fn()
		mockUseTemplates({ refresh })
		vi.mocked(api.putTemplate).mockRejectedValueOnce(new ApiError(409, 'template already exists'))

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /new template/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'dev-template' } })
		fireEvent.change(screen.getByLabelText('Variable'), { target: { value: 'API_URL' } })
		fireEvent.change(screen.getByLabelText('Value'), { target: { value: 'x' } })
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(screen.getByText('template already exists')).toBeInTheDocument()
		})
		expect(screen.getByLabelText('Name')).toHaveValue('dev-template')
		expect(refresh).not.toHaveBeenCalled()
		expect(screen.queryByText(/never shown again/)).not.toBeInTheDocument()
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
		// The edit dialog notes that a value left empty keeps the stored one,
		// and that Remove deletes a variable.
		expect(screen.getByText(/Leave a value empty to keep the stored one/)).toBeInTheDocument()

		fireEvent.change(valueFields[0], { target: { value: 'new-secret' } })
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		// The retyped value goes in; the row left empty is sent as null, which
		// keeps the stored value on the parent (nothing is dropped).
		await waitFor(() => {
			expect(vi.mocked(api.putTemplate)).toHaveBeenCalledWith('dev-template', {
				API_URL: 'new-secret',
				DB_HOST: null,
			}, { create: false })
		})
	})

	it('Edit then Save without typing keeps every stored variable', async () => {
		mockUseTemplates()
		vi.mocked(api.putTemplate).mockResolvedValueOnce({ ok: true })

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(vi.mocked(api.putTemplate)).toHaveBeenCalledWith('dev-template', {
				API_URL: null,
				DB_HOST: null,
			}, { create: false })
		})
	})

	it('removes a variable only through its Remove button', async () => {
		mockUseTemplates()
		vi.mocked(api.putTemplate).mockResolvedValueOnce({ ok: true })

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))
		// Stored names are fixed: a rename would drop the stored value.
		const varFields = screen.getAllByLabelText('Variable') as HTMLInputElement[]
		expect(varFields.every((f) => f.disabled)).toBe(true)

		fireEvent.click(screen.getByRole('button', { name: 'Remove DB_HOST' }))
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		await waitFor(() => {
			expect(vi.mocked(api.putTemplate)).toHaveBeenCalledWith('dev-template', { API_URL: null }, { create: false })
		})
	})

	it('names each row\'s Value field and Remove button after its variable, keeping the visible labels', () => {
		mockUseTemplates()

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))
		fireEvent.click(screen.getByRole('button', { name: /add variable/i }))

		// The stored rows go by their variable; the new row, still unnamed, by
		// its position.
		const valueFields = screen.getAllByLabelText('Value')
		expect(valueFields).toHaveLength(3)
		expect(screen.getByLabelText('Value for API_URL')).toBe(valueFields[0])
		expect(screen.getByLabelText('Value for DB_HOST')).toBe(valueFields[1])
		expect(screen.getByLabelText('Value for row 3')).toBe(valueFields[2])
		expect(screen.getByRole('button', { name: 'Remove API_URL' })).toHaveTextContent(/^Remove$/)
		expect(screen.getByRole('button', { name: 'Remove DB_HOST' })).toHaveTextContent(/^Remove$/)
		expect(screen.getByRole('button', { name: 'Remove row 3' })).toHaveTextContent(/^Remove$/)

		// Naming the new row's variable names its controls too.
		fireEvent.change(screen.getAllByLabelText('Variable')[2], { target: { value: 'LOG_LEVEL' } })
		expect(screen.getByLabelText('Value for LOG_LEVEL')).toBe(valueFields[2])
		expect(screen.getByRole('button', { name: 'Remove LOG_LEVEL' })).toBeInTheDocument()
	})

	it('names each row\'s Variable field after its position, keeping the visible label', () => {
		mockUseTemplates()

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))
		fireEvent.click(screen.getByRole('button', { name: /add variable/i }))

		const varFields = screen.getAllByLabelText('Variable')
		expect(varFields).toHaveLength(3)
		expect(screen.getByLabelText('Variable for row 1')).toBe(varFields[0])
		expect(screen.getByLabelText('Variable for row 2')).toBe(varFields[1])
		expect(screen.getByLabelText('Variable for row 3')).toBe(varFields[2])
		expect(screen.getByRole('textbox', { name: 'Variable for row 1' })).toHaveValue('API_URL')

		// Typing the name keeps the field's own name: it goes by position.
		fireEvent.change(varFields[2], { target: { value: 'LOG_LEVEL' } })
		expect(screen.getByRole('textbox', { name: 'Variable for row 3' })).toHaveValue('LOG_LEVEL')
	})

	it('names each template\'s Edit, Push to tags and Delete buttons after the template, keeping the visible text', async () => {
		mockUseTemplates({ templates: [...templates, { name: 'prod-template', varNames: ['API_URL'] }] })
		vi.spyOn(window, 'confirm').mockReturnValue(true)

		render(<Templates />)

		for (const name of ['dev-template', 'prod-template']) {
			expect(screen.getByRole('button', { name: `Edit template ${name}` })).toHaveTextContent(/^Edit$/)
			expect(screen.getByRole('button', { name: `Push to tags from template ${name}` })).toHaveTextContent(/^Push to tags$/)
			expect(screen.getByRole('button', { name: `Delete template ${name}` })).toHaveTextContent(/^Delete$/)
		}

		// Each button acts on its own template.
		fireEvent.click(screen.getByRole('button', { name: 'Edit template prod-template' }))
		expect(screen.getByRole('dialog', { name: /^Edit prod-template/ })).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Push to tags from template prod-template' }))
		expect(screen.getByRole('dialog', { name: 'Push prod-template to machines with tags' })).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		vi.mocked(api.deleteTemplate).mockResolvedValueOnce({ ok: true })
		fireEvent.click(screen.getByRole('button', { name: 'Delete template prod-template' }))
		await waitFor(() => {
			expect(vi.mocked(api.deleteTemplate)).toHaveBeenCalledWith('prod-template')
		})
	})

	it('refuses a variable listed twice instead of sending it', () => {
		mockUseTemplates()

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))
		fireEvent.click(screen.getByRole('button', { name: /add variable/i }))
		const varFields = screen.getAllByLabelText('Variable')
		fireEvent.change(varFields[2], { target: { value: 'API_URL' } })
		fireEvent.click(screen.getByRole('button', { name: /save/i }))

		expect(screen.getByText('Variable API_URL appears twice.')).toBeInTheDocument()
		expect(vi.mocked(api.putTemplate)).not.toHaveBeenCalled()
	})

	it('names a row that repeats a variable after its position too, so the two rows stay apart', () => {
		mockUseTemplates()

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /edit/i }))
		fireEvent.click(screen.getByRole('button', { name: /add variable/i }))
		const valueFields = screen.getAllByLabelText('Value')
		fireEvent.change(screen.getAllByLabelText('Variable')[2], { target: { value: 'API_URL' } })

		// The first API_URL row keeps its name; the repeat adds its position.
		expect(screen.getByLabelText('Value for API_URL')).toBe(valueFields[0])
		expect(screen.getByLabelText('Value for API_URL (row 3)')).toBe(valueFields[2])
		expect(screen.getByRole('button', { name: 'Remove API_URL' })).toHaveTextContent(/^Remove$/)
		expect(screen.getByRole('button', { name: 'Remove API_URL (row 3)' })).toHaveTextContent(/^Remove$/)
		expectUniqueControlNames()

		// Removing the repeat leaves the first row as it was.
		fireEvent.click(screen.getByRole('button', { name: 'Remove API_URL (row 3)' }))
		expect(screen.getAllByLabelText('Value')).toHaveLength(2)
		expect(screen.getByRole('textbox', { name: 'Variable for row 1' })).toHaveValue('API_URL')
		expect(screen.queryByLabelText('Value for API_URL (row 3)')).not.toBeInTheDocument()
	})

	it('names the close buttons of the saved note and the delete error apart when both show', async () => {
		mockUseTemplates({ templates: [...templates, { name: 'prod-template', varNames: [] }] })
		vi.mocked(api.putTemplate).mockResolvedValueOnce({ ok: true })
		vi.mocked(api.deleteTemplate).mockRejectedValueOnce(new ApiError(500, 'internal error'))
		vi.spyOn(window, 'confirm').mockReturnValue(true)

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: 'Edit template dev-template' }))
		fireEvent.click(screen.getByRole('button', { name: /save/i }))
		expect(await screen.findByText(/never shown again/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Delete template prod-template' }))
		expect(await screen.findByText('internal error')).toBeInTheDocument()

		expect(screen.getByRole('button', { name: 'Close saved note' })).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Close delete error' })).toBeInTheDocument()
		expectUniqueControlNames()

		// Each closes its own message.
		fireEvent.click(screen.getByRole('button', { name: 'Close delete error' }))
		expect(screen.queryByText('internal error')).not.toBeInTheDocument()
		expect(screen.getByText(/never shown again/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: 'Close saved note' }))
		expect(screen.queryByText(/never shown again/)).not.toBeInTheDocument()
	})

	it('gives every control in its dialogs a name of its own', async () => {
		mockUseTemplates()

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: 'New template' }))
		fireEvent.click(screen.getByRole('button', { name: /add variable/i }))
		expectUniqueControlNames()
		fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Edit template dev-template' }))
		fireEvent.click(screen.getByRole('button', { name: /add variable/i }))
		expectUniqueControlNames()
		fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: 'Push to tags from template dev-template' }))
		expectUniqueControlNames()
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
				// As the hub answers: an offline machine is skipped, never an
				// error; a relay failure carries the hub's message and code.
				{ machine: 'laptop', ok: true },
				{ machine: 'desktop', ok: false, error: 'agent did not answer in time', code: 'timeout' },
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

	it('cannot be closed while a push runs, so its answer lands in its own dialog and Push stays off until then', async () => {
		mockUseTemplates({ templates: [{ name: 'tpl-a', varNames: ['API_URL'] }, { name: 'tpl-b', varNames: ['DB_HOST'] }] })
		let answer: (value: { results: api.FanoutResult[] }) => void = () => {}
		vi.mocked(api.pushTemplate).mockImplementationOnce(() => new Promise((resolve) => {
			answer = resolve
		}))

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: 'Push to tags from template tpl-a' }))
		const dialog = screen.getByRole('dialog', { name: 'Push tpl-a to machines with tags' })
		fireEvent.change(screen.getByLabelText('Tags (comma separated)'), { target: { value: 'work' } })
		fireEvent.click(screen.getByRole('button', { name: 'Push' }))

		// While the hub relays: no Cancel, no Escape, no second push.
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
		fireEvent.keyDown(dialog, { key: 'Escape' })
		expect(screen.getByRole('dialog', { name: 'Push tpl-a to machines with tags' })).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Loading...' })).toBeDisabled()

		await act(async () => {
			answer({ results: [{ machine: 'laptop', ok: true }] })
		})
		expect(screen.getByRole('dialog', { name: 'Push tpl-a to machines with tags' })).toHaveTextContent('laptop: ok')

		// Once answered it closes, and the next dialog starts empty.
		fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
		await waitFor(() => {
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		})
		fireEvent.click(screen.getByRole('button', { name: 'Push to tags from template tpl-b' }))
		expect(screen.getByRole('dialog', { name: 'Push tpl-b to machines with tags' })).not.toHaveTextContent('laptop')
		expect(vi.mocked(api.pushTemplate)).toHaveBeenCalledTimes(1)
	})

	it('cannot be closed while a failing push runs either, and then shows its error', async () => {
		mockUseTemplates()
		let fail: (reason: Error) => void = () => {}
		vi.mocked(api.pushTemplate).mockImplementationOnce(() => new Promise((_, reject) => {
			fail = reject
		}))

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /push to tags/i }))
		fireEvent.change(screen.getByLabelText('Tags (comma separated)'), { target: { value: 'work' } })
		fireEvent.click(screen.getByRole('button', { name: 'Push' }))
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()

		await act(async () => {
			fail(new ApiError(500, 'internal error'))
		})
		expect(screen.getByText('Push failed: internal error')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
		expect(screen.getByRole('button', { name: 'Push' })).toBeEnabled()
	})

	it('says so when no machine has the tags', async () => {
		mockUseTemplates()
		// The hub answers 200 with no results when no machine has the tags.
		vi.mocked(api.pushTemplate).mockResolvedValueOnce({ results: [] })

		render(<Templates />)
		fireEvent.click(screen.getByRole('button', { name: /push to tags/i }))
		fireEvent.change(screen.getByLabelText('Tags (comma separated)'), { target: { value: 'nowhere' } })
		fireEvent.click(screen.getByRole('button', { name: 'Push' }))

		expect(await screen.findByText('No machine has these tags, so nothing was pushed.')).toBeInTheDocument()
	})
})
