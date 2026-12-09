import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent, within } from '@testing-library/react'
import { RequestForm } from './RequestForm'
import type { PackagesOptionsResponse } from '../../api/phaseF'
import type { PackagesCreateFlow, PackagesOptionsFlow } from '../../hooks/usePhaseF'
import { MACHINE, optionsAnswer } from './packagesFixtures'

// The form on its own, with the options it is given: what it asks for when
// the machine's options change while it is open (they are loaded again after
// a failure, with "Load again").

const idleCreate: PackagesCreateFlow = { running: false, failure: null, reset: vi.fn(), create: vi.fn() }

function loaded(options: PackagesOptionsResponse): PackagesOptionsFlow {
	return { options, loading: false, failure: null, load: vi.fn() }
}

function renderForm(options: PackagesOptionsResponse) {
	const onSubmit = vi.fn()
	const props = { open: true, machine: MACHINE, allowed: true, create: idleCreate, onSubmit, onReload: vi.fn(), onClose: vi.fn() }
	const view = render(<RequestForm {...props} options={loaded(options)} />)
	const answerWith = (next: PackagesOptionsResponse) => view.rerender(<RequestForm {...props} options={loaded(next)} />)
	return { onSubmit, answerWith }
}

function dialog(): HTMLElement {
	return screen.getByRole('dialog', { name: `Ask ${MACHINE} for packages` })
}

function submit(code = '123456') {
	fireEvent.change(within(dialog()).getByLabelText('TOTP Code'), { target: { value: code } })
	fireEvent.click(within(dialog()).getByRole('button', { name: 'Ask the machine' }))
}

describe('RequestForm', () => {
	it('asks only for the catalog names the machine offers now', () => {
		const { onSubmit, answerWith } = renderForm(optionsAnswer)
		fireEvent.click(within(dialog()).getByRole('tab', { name: 'Built-in catalog' }))
		fireEvent.click(within(dialog()).getByRole('checkbox', { name: 'git' }))
		fireEvent.click(within(dialog()).getByRole('checkbox', { name: 'jq' }))
		expect(within(dialog()).getByText('Asks for the packages: git, jq')).toBeInTheDocument()

		// Loaded again, the machine's catalog lacks jq.
		answerWith({ ...optionsAnswer, catalog: { ...optionsAnswer.catalog, names: ['git', 'ripgrep'] } })
		expect(within(dialog()).getByText('Asks for the packages: git')).toBeInTheDocument()
		expect(within(dialog()).getByText('1 of 32 packages selected')).toBeInTheDocument()
		submit()

		expect(onSubmit).toHaveBeenCalledTimes(1)
		expect(onSubmit).toHaveBeenCalledWith({ kind: 'names', names: ['git'] }, '123456')
	})

	it('asks only for the groups the machine offers now, and for nothing once none is left', () => {
		const { onSubmit, answerWith } = renderForm(optionsAnswer)
		fireEvent.click(within(dialog()).getByRole('checkbox', { name: 'base (4 packages)' }))
		fireEvent.click(within(dialog()).getByRole('checkbox', { name: 'dev (2 packages)' }))

		// Loaded again, the machine's package file lacks dev.
		answerWith({ ...optionsAnswer, file: { ...optionsAnswer.file, groups: [{ name: 'base', items: 5 }] } })
		expect(within(dialog()).getByText('Asks for the groups: base')).toBeInTheDocument()
		submit()
		expect(onSubmit).toHaveBeenLastCalledWith({ kind: 'groups', names: ['base'] }, '123456')

		// Loaded again, it lists neither: nothing can be asked for.
		answerWith({ ...optionsAnswer, file: { ...optionsAnswer.file, groups: [{ name: 'tools', items: 1 }] } })
		expect(within(dialog()).getByText('Choose groups or packages first.')).toBeInTheDocument()
		fireEvent.change(within(dialog()).getByLabelText('TOTP Code'), { target: { value: '654321' } })
		expect(within(dialog()).getByRole('button', { name: 'Ask the machine' })).toBeDisabled()
		expect(onSubmit).toHaveBeenCalledTimes(1)
	})

	it('asks for nothing while the tab does not allow a new request', () => {
		const onSubmit = vi.fn()
		render(
			<RequestForm
				open
				machine={MACHINE}
				allowed={false}
				options={loaded(optionsAnswer)}
				create={idleCreate}
				onSubmit={onSubmit}
				onReload={vi.fn()}
				onClose={vi.fn()}
			/>,
		)
		fireEvent.click(within(dialog()).getByRole('checkbox', { name: 'base (4 packages)' }))
		submit()

		expect(within(dialog()).getByRole('button', { name: 'Ask the machine' })).toBeDisabled()
		expect(onSubmit).not.toHaveBeenCalled()
	})
})
