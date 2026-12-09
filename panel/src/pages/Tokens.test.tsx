import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { Tokens } from './Tokens'
import * as api from '../api/phaseD'
import type { TokenInfo } from '../api/phaseD'
import { useTokens } from '../hooks/usePhaseD'

vi.mock('../api/phaseD', () => ({
	createToken: vi.fn(),
	revokeToken: vi.fn(),
}))

vi.mock('../hooks/usePhaseD', () => ({
	useTokens: vi.fn(),
}))

const tokens: TokenInfo[] = [
	{
		name: 'ci-token',
		prefix: 'envmgr_ab12cd34',
		scopes: ['read', 'profiles:write'],
		createdAt: '2026-12-01T10:00:00Z',
		expiresAt: '2027-03-01T10:00:00Z',
		lastUsedAt: '2026-12-06T09:00:00Z',
	},
]

describe('Tokens', () => {
	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	function mockUseTokens(overrides: Partial<ReturnType<typeof useTokens>> = {}) {
		vi.mocked(useTokens).mockReturnValue({
			tokens,
			loading: false,
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	it('lists tokens with prefix, scopes and last used', () => {
		mockUseTokens()
		render(<Tokens />)

		expect(screen.getByText('ci-token')).toBeInTheDocument()
		expect(screen.getByText('envmgr_ab12cd34')).toBeInTheDocument()
		expect(screen.getByText('read')).toBeInTheDocument()
		expect(screen.getByText('profiles:write')).toBeInTheDocument()
	})

	it('disables save while expiry is missing: expiry is required', () => {
		mockUseTokens()
		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /new token/i }))

		const save = screen.getByRole('button', { name: /^create$/i })
		// No expiry chosen yet: save stays disabled even with a name filled in.
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci' } })
		expect(save).toBeDisabled()
		expect(screen.getByText(/expiry is required/i)).toBeInTheDocument()

		// Picking a preset unlocks save.
		const expiry = screen.getByRole('combobox', { name: /expires/i })
		fireEvent.mouseDown(expiry)
		fireEvent.click(screen.getByRole('option', { name: '30 days' }))
		expect(save).toBeEnabled()

		// The custom date option needs a valid ISO date before save unlocks.
		fireEvent.mouseDown(expiry)
		fireEvent.click(screen.getByRole('option', { name: 'Custom date' }))
		expect(save).toBeDisabled()

		fireEvent.change(screen.getByLabelText('Custom date'), { target: { value: '2027-03-01' } })
		expect(save).toBeEnabled()
	})

	it('creates a token: POST with name, scopes and expiry; token shown once with copy button', async () => {
		const refresh = vi.fn()
		mockUseTokens({ refresh })
		vi.mocked(api.createToken).mockResolvedValueOnce({
			token: 'envmgr_' + 'a'.repeat(64),
			info: { ...tokens[0], name: 'ci' },
		})
		const clipboard = vi.fn().mockResolvedValue(undefined)
		Object.defineProperty(navigator, 'clipboard', { value: { writeText: clipboard }, configurable: true })

		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /new token/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci' } })
		fireEvent.click(screen.getByRole('checkbox', { name: 'webhooks:admin' }))
		const expiry = screen.getByRole('combobox', { name: /expires/i })
		fireEvent.mouseDown(expiry)
		fireEvent.click(screen.getByRole('option', { name: '30 days' }))
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.createToken)).toHaveBeenCalledWith(
				{ name: 'ci', scopes: ['read', 'webhooks:admin'], expires: '30d' },
			)
		})
		await waitFor(() => {
			expect(screen.getByText('envmgr_' + 'a'.repeat(64))).toBeInTheDocument()
		})
		expect(screen.getByText(/never again/i)).toBeInTheDocument()
		expect(screen.getByRole('button', { name: /copy/i })).toBeInTheDocument()
		expect(refresh).toHaveBeenCalledTimes(1)

		fireEvent.click(screen.getByRole('button', { name: /copy/i }))
		await waitFor(() => {
			expect(clipboard).toHaveBeenCalledWith('envmgr_' + 'a'.repeat(64))
		})
	})

	it('never re-appears after the dialog is closed', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockResolvedValueOnce({
			token: 'envmgr_' + 'b'.repeat(64),
			info: tokens[0],
		})

		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /new token/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci' } })
		const expiry = screen.getByRole('combobox', { name: /expires/i })
		fireEvent.mouseDown(expiry)
		fireEvent.click(screen.getByRole('option', { name: '30 days' }))
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(screen.getByText('envmgr_' + 'b'.repeat(64))).toBeInTheDocument()
		})
		fireEvent.click(screen.getByRole('button', { name: /apply/i }))

		expect(screen.queryByText('envmgr_' + 'b'.repeat(64))).not.toBeInTheDocument()
		expect(screen.queryByText(/never again/i)).not.toBeInTheDocument()
	})

	it('revokes a token through ConfirmDialog: DELETE called', async () => {
		const refresh = vi.fn()
		mockUseTokens({ refresh })
		vi.mocked(api.revokeToken).mockResolvedValueOnce({ ok: true })

		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /revoke/i }))

		// ConfirmDialog, not window.confirm.
		expect(screen.getByText(/Revoke token ci-token\?/)).toBeInTheDocument()
		fireEvent.click(screen.getByRole('button', { name: /^revoke$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.revokeToken)).toHaveBeenCalledWith('ci-token')
		})
		await waitFor(() => {
			expect(refresh).toHaveBeenCalledTimes(1)
		})
	})

	it('shows an error when revocation fails', async () => {
		mockUseTokens()
		vi.mocked(api.revokeToken).mockRejectedValueOnce(new Error('forbidden'))

		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /revoke/i }))
		fireEvent.click(screen.getByRole('button', { name: /^revoke$/i }))

		await waitFor(() => {
			expect(screen.getByText(/Token revocation failed/)).toBeInTheDocument()
			expect(screen.getByText(/forbidden/)).toBeInTheDocument()
		})
	})
})
