import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { Tokens } from './Tokens'
import * as api from '../api/phaseD'
import type { CreateTokenResponse, TokenInfo } from '../api/phaseD'
import { ApiError } from '../api/http'
import { useTokens } from '../hooks/usePhaseD'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

vi.mock('../api/phaseD', () => ({
	createToken: vi.fn(),
	revokeToken: vi.fn(),
}))

vi.mock('../hooks/usePhaseD', () => ({
	useTokens: vi.fn(),
}))

// Shaped like GET /api/v1/tokens: lastUsedAt is left out until first use.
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

function setClipboard(writeText: ((text: string) => Promise<void>) | undefined) {
	Object.defineProperty(navigator, 'clipboard', {
		value: writeText ? { writeText } : undefined,
		configurable: true,
	})
}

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

	function chooseExpiry(option: string) {
		const expiry = screen.getByRole('combobox', { name: /expires/i })
		fireEvent.mouseDown(expiry)
		fireEvent.click(screen.getByRole('option', { name: option }))
	}

	// fillCreateForm opens the dialog and fills a valid form.
	function fillCreateForm(totp = '123456') {
		fireEvent.click(screen.getByRole('button', { name: /new token/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci' } })
		chooseExpiry('30 days')
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: totp } })
	}

	function created(token: string): CreateTokenResponse {
		return { token, info: { ...tokens[0], name: 'ci' } }
	}

	it('lists tokens with prefix, scopes and last used', () => {
		mockUseTokens()
		render(<Tokens />)

		expect(screen.getByText('ci-token')).toBeInTheDocument()
		expect(screen.getByText('envmgr_ab12cd34')).toBeInTheDocument()
		expect(screen.getByText('read')).toBeInTheDocument()
		expect(screen.getByText('profiles:write')).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('disables save while expiry is missing: expiry is required', () => {
		mockUseTokens()
		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /new token/i }))

		const save = screen.getByRole('button', { name: /^create$/i })
		// No expiry chosen yet: save stays disabled even with a name (and the
		// TOTP code creating a token asks for) filled in.
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci' } })
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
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

	it('needs a 6-digit TOTP code before save unlocks', () => {
		mockUseTokens()
		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /new token/i }))
		fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'ci' } })
		chooseExpiry('30 days')

		const save = screen.getByRole('button', { name: /^create$/i })
		expect(save).toBeDisabled()
		const totp = screen.getByLabelText('TOTP Code')
		fireEvent.change(totp, { target: { value: '12a345' } })
		expect(totp).toHaveValue('12345')
		expect(save).toBeDisabled()
		fireEvent.change(totp, { target: { value: '123456' } })
		expect(save).toBeEnabled()
	})

	it('refuses a name outside the hub rule (D8)', () => {
		mockUseTokens()
		render(<Tokens />)
		fillCreateForm()

		const save = screen.getByRole('button', { name: /^create$/i })
		const name = screen.getByLabelText('Name')
		fireEvent.change(name, { target: { value: 'ci token' } })
		expect(save).toBeDisabled()
		expect(name).toHaveAttribute('aria-invalid', 'true')

		fireEvent.change(name, { target: { value: '.ci' } })
		expect(save).toBeDisabled()

		fireEvent.change(name, { target: { value: 'ci_token-1.prod' } })
		expect(save).toBeEnabled()
	})

	it('creates a token: POST with name, scopes, expiry and TOTP; token shown once with copy button', async () => {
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
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.createToken)).toHaveBeenCalledWith(
				{ name: 'ci', scopes: ['read', 'webhooks:admin'], expires: '30d', totp: '123456' },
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
		await waitFor(() => {
			expect(screen.getByText('Copied')).toBeInTheDocument()
		})
	})

	it('shows a wrong TOTP code in the dialog, clears the code and keeps the form', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockRejectedValueOnce(new ApiError(401, 'invalid TOTP code'))

		render(<Tokens />)
		fillCreateForm('000000')
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(screen.getByText(/Token creation failed: Wrong or already used code/)).toBeInTheDocument()
		})
		expect(screen.getByLabelText('TOTP Code')).toHaveValue('')
		expect(screen.getByLabelText('Name')).toHaveValue('ci')
		expect(screen.getByRole('button', { name: /^create$/i })).toBeDisabled()
	})

	it('cannot be dismissed while the create request runs or while the token is shown', async () => {
		mockUseTokens()
		let resolveCreate: (value: CreateTokenResponse) => void = () => {}
		vi.mocked(api.createToken).mockReturnValueOnce(new Promise<CreateTokenResponse>((resolve) => {
			resolveCreate = resolve
		}))

		render(<Tokens />)
		fillCreateForm()
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		// Escape while the request runs: the dialog stays (the answer holds
		// the only copy of the token).
		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(screen.getByRole('dialog')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: /cancel/i })).toBeDisabled()

		await act(async () => {
			resolveCreate(created('envmgr_' + 'd'.repeat(64)))
		})
		expect(screen.getByText('envmgr_' + 'd'.repeat(64))).toBeInTheDocument()

		fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
		expect(screen.getByText('envmgr_' + 'd'.repeat(64))).toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: 'Done, I have copied it' }))
		expect(screen.queryByText('envmgr_' + 'd'.repeat(64))).not.toBeInTheDocument()
	})

	it('closes the show-once dialog with a button that says it closes, not Apply', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockResolvedValueOnce(created('envmgr_' + '2'.repeat(64)))

		render(<Tokens />)
		fillCreateForm()
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))
		await waitFor(() => {
			expect(screen.getByText('envmgr_' + '2'.repeat(64))).toBeInTheDocument()
		})

		const dialog = screen.getByRole('dialog')
		expect(within(dialog).queryByRole('button', { name: /apply/i })).not.toBeInTheDocument()
		fireEvent.click(within(dialog).getByRole('button', { name: 'Done, I have copied it' }))

		expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
		expect(screen.queryByText('envmgr_' + '2'.repeat(64))).not.toBeInTheDocument()
	})

	it('keeps the token on screen when the list refresh after create fails', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockResolvedValueOnce(created('envmgr_' + 'e'.repeat(64)))

		const { rerender } = render(<Tokens />)
		fillCreateForm()
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))
		await waitFor(() => {
			expect(screen.getByText('envmgr_' + 'e'.repeat(64))).toBeInTheDocument()
		})

		// The follow-up refresh fails (the hub answers a storage fault as 500
		// "internal error").
		mockUseTokens({ tokens: [], error: 'internal error' })
		rerender(<Tokens />)

		expect(screen.getByText('internal error')).toBeInTheDocument()
		expect(screen.getByText('envmgr_' + 'e'.repeat(64))).toBeInTheDocument()
	})

	it('says when copying fails and selects the token for a manual copy', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockResolvedValueOnce(created('envmgr_' + 'f'.repeat(64)))
		setClipboard(vi.fn().mockRejectedValue(new DOMException('Document is not focused.', 'NotAllowedError')))

		render(<Tokens />)
		fillCreateForm()
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))
		await waitFor(() => {
			expect(screen.getByText('envmgr_' + 'f'.repeat(64))).toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: /^copy$/i }))

		await waitFor(() => {
			expect(screen.getByText(/Copying failed/)).toBeInTheDocument()
		})
		expect(screen.queryByText('Copied')).not.toBeInTheDocument()
		expect(window.getSelection()?.toString()).toBe('envmgr_' + 'f'.repeat(64))
		expect(screen.getByRole('button', { name: /select all/i })).toBeInTheDocument()
	})

	it('says when there is no clipboard at all', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockResolvedValueOnce(created('envmgr_' + '1'.repeat(64)))
		setClipboard(undefined)

		render(<Tokens />)
		fillCreateForm()
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))
		await waitFor(() => {
			expect(screen.getByText('envmgr_' + '1'.repeat(64))).toBeInTheDocument()
		})

		fireEvent.click(screen.getByRole('button', { name: /^copy$/i }))

		await waitFor(() => {
			expect(screen.getByText(/Copying failed/)).toBeInTheDocument()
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
		fireEvent.change(screen.getByLabelText('TOTP Code'), { target: { value: '123456' } })
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))

		await waitFor(() => {
			expect(screen.getByText('envmgr_' + 'b'.repeat(64))).toBeInTheDocument()
		})
		fireEvent.click(screen.getByRole('button', { name: 'Done, I have copied it' }))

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

	it('names each Revoke button after its token, keeping the visible text', async () => {
		const deployBot: TokenInfo = {
			name: 'deploy-bot',
			prefix: 'envmgr_ef56ab78',
			scopes: ['read'],
			createdAt: '2026-12-02T10:00:00Z',
			expiresAt: '2027-01-01T10:00:00Z',
		}
		mockUseTokens({ tokens: [...tokens, deployBot] })

		render(<Tokens />)

		for (const name of ['ci-token', 'deploy-bot']) {
			const button = screen.getByRole('button', { name: `Revoke token ${name}` })
			expect(screen.getByRole('row', { name: new RegExp(`^${name} `) })).toContainElement(button)
			expect(button).toHaveTextContent(/^Revoke$/)
		}

		// The button revokes its own token.
		fireEvent.click(screen.getByRole('button', { name: 'Revoke token deploy-bot' }))
		expect(screen.getByText(/Revoke token deploy-bot\?/)).toBeInTheDocument()
		vi.mocked(api.revokeToken).mockResolvedValueOnce({ ok: true })
		fireEvent.click(screen.getByRole('button', { name: /^revoke$/i }))

		await waitFor(() => {
			expect(vi.mocked(api.revokeToken)).toHaveBeenCalledWith('deploy-bot')
		})
	})

	it('gives every control in its dialogs a name of its own', async () => {
		mockUseTokens()
		vi.mocked(api.createToken).mockResolvedValueOnce(created('envmgr_' + 'c'.repeat(64)))
		vi.mocked(api.revokeToken).mockRejectedValueOnce(new ApiError(404, 'unknown token'))

		render(<Tokens />)
		fillCreateForm()
		chooseExpiry('Custom date')
		expectUniqueControlNames()
		chooseExpiry('30 days')
		fireEvent.click(screen.getByRole('button', { name: /^create$/i }))
		expect(await screen.findByText('envmgr_' + 'c'.repeat(64))).toBeInTheDocument()
		expectUniqueControlNames()
		fireEvent.click(screen.getByRole('button', { name: 'Done, I have copied it' }))

		fireEvent.click(screen.getByRole('button', { name: 'Revoke token ci-token' }))
		expectUniqueControlNames()
		fireEvent.click(screen.getByRole('button', { name: /^revoke$/i }))
		expect(await screen.findByText(/Token revocation failed/)).toBeInTheDocument()
		expectUniqueControlNames()
	})

	it('shows an error when revocation fails', async () => {
		mockUseTokens()
		// The token was revoked elsewhere in the meantime.
		vi.mocked(api.revokeToken).mockRejectedValueOnce(new ApiError(404, 'unknown token'))

		render(<Tokens />)
		fireEvent.click(screen.getByRole('button', { name: /revoke/i }))
		fireEvent.click(screen.getByRole('button', { name: /^revoke$/i }))

		await waitFor(() => {
			expect(screen.getByText(/Token revocation failed/)).toBeInTheDocument()
			expect(screen.getByText(/unknown token/)).toBeInTheDocument()
		})
	})
})
