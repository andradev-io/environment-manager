import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { Audit } from './Audit'
import * as api from '../api/phasec'
import type { AuditEntry } from '../api/phasec'
import { useAudit } from '../hooks/usePhaseC'

vi.mock('../api/phasec', () => ({
	fetchAuditRaw: vi.fn(),
}))

vi.mock('../hooks/usePhaseC', () => ({
	useAudit: vi.fn(),
}))

const entries: AuditEntry[] = [
	{
		ts: '2026-12-07T10:00:00Z',
		who: 'admin',
		machine: 'laptop',
		op: 'profiles.set',
		profile: 'dev',
		variable: 'API_URL',
		result: 'ok',
	},
	{
		ts: '2026-12-07T09:00:00Z',
		who: 'admin',
		machine: 'desktop',
		op: 'profiles.delete',
		profile: 'old',
		result: 'error',
		error: 'agent is offline',
	},
]

describe('Audit', () => {
	beforeEach(() => {
		vi.clearAllMocks()
	})

	afterEach(() => {
		vi.restoreAllMocks()
	})

	function mockUseAudit(overrides: Partial<ReturnType<typeof useAudit>> = {}) {
		vi.mocked(useAudit).mockReturnValue({
			entries,
			loading: false,
			error: null,
			refresh: vi.fn(),
			...overrides,
		})
	}

	it('renders audit entries with result and error text', () => {
		mockUseAudit()
		render(<Audit />)

		expect(screen.getByText('AUDIT LOG')).toBeInTheDocument()
		expect(screen.getByText('profiles.set')).toBeInTheDocument()
		expect(screen.getByText('profiles.delete')).toBeInTheDocument()
		expect(screen.getByText('API_URL')).toBeInTheDocument()
		expect(screen.getByText('agent is offline')).toBeInTheDocument()
		expect(screen.getByText('ok')).toBeInTheDocument()
		expect(screen.getByText('error')).toBeInTheDocument()
	})

	it('shows the empty state when there are no entries', () => {
		mockUseAudit({ entries: [] })
		render(<Audit />)

		expect(screen.getByText(/No audit entries yet/)).toBeInTheDocument()
	})

	it('shows the error state with retry', () => {
		mockUseAudit({ error: 'forbidden', entries: [] })
		render(<Audit />)

		expect(screen.getByText('forbidden')).toBeInTheDocument()
		expect(screen.getByRole('button', { name: /retry/i })).toBeInTheDocument()
	})

	it('downloads the raw audit JSON when Export is clicked', async () => {
		mockUseAudit()
		vi.mocked(api.fetchAuditRaw).mockResolvedValueOnce('[{"result":"ok"}]')

		const createObjectURL = vi.fn(() => 'blob:test')
		const revokeObjectURL = vi.fn()
		Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
		Object.defineProperty(URL, 'revokeObjectURL', { value: revokeObjectURL, configurable: true })
		const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

		render(<Audit />)
		fireEvent.click(screen.getByRole('button', { name: /export/i }))

		await waitFor(() => {
			expect(vi.mocked(api.fetchAuditRaw)).toHaveBeenCalledWith(200)
		})
		await waitFor(() => {
			expect(clickSpy).toHaveBeenCalledTimes(1)
		})
		expect(createObjectURL).toHaveBeenCalledTimes(1)
		expect(revokeObjectURL).toHaveBeenCalledTimes(1)
	})

	it('shows an error when the export request fails', async () => {
		mockUseAudit()
		vi.mocked(api.fetchAuditRaw).mockRejectedValueOnce(new Error('boom'))

		render(<Audit />)
		fireEvent.click(screen.getByRole('button', { name: /export/i }))

		await waitFor(() => {
			expect(screen.getByText(/Export failed/)).toBeInTheDocument()
		})
	})
})
