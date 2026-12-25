import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { RemoveGrantDialog } from './RemoveGrantDialog'
import * as client from '../../api/client'
import { ApiError } from '../../api/http'

vi.mock('../../api/client', () => ({
	removeGrant: vi.fn(),
}))

describe('RemoveGrantDialog', () => {
	const defaultProps = {
		open: true,
		machine: 'laptop',
		cap: 'hosts',
		role: 'rw',
		caps: ['inventory', 'hosts'],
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

	it('gives the real steps to add the grant back: revoke, invite under the same name with the machine\'s grants, join --force', () => {
		const { rerender } = render(<RemoveGrantDialog {...defaultProps} />)
		const warning = screen.getByText(/reduces what the parent may do/)
		expect(warning).toHaveTextContent('`envmgr parent revoke laptop`')
		expect(warning).toHaveTextContent('`envmgr parent invite --name laptop --allow-hosts`;')
		expect(warning).toHaveTextContent('`envmgr join <code> --force`')
		expect(warning).toHaveTextContent("The revoke also drops the machine's tags.")
		expect(warning).not.toHaveTextContent(/granted again at the machine/)

		// Inventory is granted unless --no-inventory; the role is kept.
		rerender(<RemoveGrantDialog {...defaultProps} cap="inventory" role="ro" caps={['inventory']} />)
		expect(screen.getByText(/reduces what the parent may do/)).toHaveTextContent('`envmgr parent invite --name laptop --read-only`;')
	})

	it('says the dotfiles allowance comes back only from the machine, not from an invite', () => {
		const { rerender } = render(<RemoveGrantDialog {...defaultProps} cap="dotfiles" caps={['inventory', 'dotfiles']} />)
		const warning = screen.getByText(/reduces what the parent may do/)
		expect(warning).toHaveTextContent('`envmgr agent allow dotfiles` on the machine')
		expect(warning).not.toHaveTextContent(/parent revoke|parent invite|join <code>/)

		// Removing an invite grant from a machine that also allows dotfiles:
		// the new join starts without that allowance, and the steps say so.
		rerender(<RemoveGrantDialog {...defaultProps} cap="hosts" caps={['inventory', 'hosts', 'dotfiles']} />)
		const hostsWarning = screen.getByText(/reduces what the parent may do/)
		expect(hostsWarning).toHaveTextContent('`envmgr parent invite --name laptop --allow-hosts`;')
		expect(hostsWarning).toHaveTextContent('run `envmgr agent allow dotfiles` on the machine after it')
	})

	it('says the packages allowance comes back only from the machine, never from a revoke and invite', () => {
		const { rerender } = render(<RemoveGrantDialog {...defaultProps} cap="packages" caps={['inventory', 'packages']} />)
		const warning = screen.getByText(/reduces what the parent may do/)
		expect(warning).toHaveTextContent('run `envmgr agent allow packages` on the machine')
		expect(warning).not.toHaveTextContent(/parent revoke|parent invite|join <code>/)

		// Removing an invite grant from a machine that also allows package
		// requests: the new join starts without that allowance.
		rerender(<RemoveGrantDialog {...defaultProps} cap="hosts" caps={['inventory', 'hosts', 'packages']} />)
		const hostsWarning = screen.getByText(/reduces what the parent may do/)
		expect(hostsWarning).toHaveTextContent('`envmgr parent invite --name laptop --allow-hosts`;')
		expect(hostsWarning).toHaveTextContent('run `envmgr agent allow packages` on the machine after it')
	})

	it('says the config allowance comes back only from the machine, never from a revoke and invite', () => {
		const { rerender } = render(<RemoveGrantDialog {...defaultProps} cap="config" caps={['inventory', 'config']} />)
		const warning = screen.getByText(/reduces what the parent may do/)
		expect(warning).toHaveTextContent('run `envmgr agent allow config` on the machine')
		expect(warning).not.toHaveTextContent(/parent revoke|parent invite|join <code>/)

		rerender(<RemoveGrantDialog {...defaultProps} cap="hosts" caps={['inventory', 'hosts', 'config']} />)
		const hostsWarning = screen.getByText(/reduces what the parent may do/)
		expect(hostsWarning).toHaveTextContent('run `envmgr agent allow config` on the machine after it')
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

	it('calls removeGrant with the machine, cap and code, then notifies with the answer', async () => {
		vi.mocked(client.removeGrant).mockResolvedValueOnce({ ok: true, cancelledDrafts: 1, openRequest: 'not_reached' })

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
		expect(defaultProps.onRemoved).toHaveBeenCalledWith({ ok: true, cancelledDrafts: 1, openRequest: 'not_reached' })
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

	it('stays open while the removal runs: Cancel and Escape do nothing until the answer', async () => {
		let answer: (v: { ok: true }) => void = () => {}
		vi.mocked(client.removeGrant).mockReturnValueOnce(new Promise((resolve) => { answer = resolve }))

		render(<RemoveGrantDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /remove grant/i }))

		expect(screen.getByRole('button', { name: /cancel/i })).toBeDisabled()
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(defaultProps.onClose).not.toHaveBeenCalled()

		answer({ ok: true })
		await waitFor(() => {
			expect(defaultProps.onClose).toHaveBeenCalledTimes(1)
		})
	})

	it('clears the spent code after a wrong one and explains it', async () => {
		vi.mocked(client.removeGrant).mockRejectedValueOnce(new ApiError(401, 'invalid TOTP code'))

		render(<RemoveGrantDialog {...defaultProps} />)
		const field = screen.getByLabelText('TOTP Code')
		fireEvent.change(field, { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /remove grant/i }))

		await waitFor(() => {
			expect(screen.getByText(/Wrong or already used code/)).toBeInTheDocument()
		})
		expect(field).toHaveValue('')
		expect(screen.getByRole('button', { name: /remove grant/i })).toBeDisabled()
	})

	it('says the session may have ended when the hub locks TOTP checks (429)', async () => {
		vi.mocked(client.removeGrant).mockRejectedValueOnce(new ApiError(429, 'invalid TOTP code'))

		render(<RemoveGrantDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /remove grant/i }))

		await waitFor(() => {
			expect(screen.getByText(/Too many wrong codes/)).toBeInTheDocument()
		})
		expect(screen.getByText(/Too many wrong codes/)).toHaveTextContent(/Five wrong codes in a row end your session: sign in again when the panel asks\./)
	})

	it('opens empty again after a successful removal: a spent code is never offered twice', async () => {
		vi.mocked(client.removeGrant).mockResolvedValueOnce({ ok: true })

		// GrantsTab keeps the dialog mounted between uses.
		const { rerender } = render(<RemoveGrantDialog {...defaultProps} />)
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /remove grant/i }))
		await waitFor(() => {
			expect(defaultProps.onRemoved).toHaveBeenCalledTimes(1)
		})

		rerender(<RemoveGrantDialog {...defaultProps} open={false} />)
		rerender(<RemoveGrantDialog {...defaultProps} cap="inventory" />)

		expect(screen.getByLabelText('TOTP Code')).toHaveValue('')
		expect(screen.getByRole('button', { name: /remove grant/i })).toBeDisabled()
	})
})
