import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, render, screen, fireEvent } from '@testing-library/react'
import { Audit } from './Audit'
import { jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import { HUB_AUDIT_OPS } from '../test-utils/hubAuditOps'

// The Audit page on the real useAudit hook and API client (Audit.test.tsx
// mocks the hook). GET /api/v1/audit answers as the hub writes it: entries
// newest first, `next` left out on the last page, and the ops the handlers
// record (a profile's hosts applied from the panel is "hosts.apply-profile").

const newestPage = {
	entries: [
		{ ts: '2026-12-07T10:00:00Z', who: 'admin', machine: 'laptop', op: 'profiles.set', profile: 'dev', variable: 'API_URL', result: 'ok' },
	],
	next: 'c1',
}

const olderPage = {
	entries: [
		{ ts: '2026-12-06T08:00:00Z', who: 'admin', machine: 'laptop', op: 'hosts.apply-profile', profile: 'dev', result: 'ok' },
	],
}

describe('Audit paging', () => {
	afterEach(() => {
		vi.restoreAllMocks()
	})

	it('uses only ops the hub writes in its fixtures', () => {
		for (const entry of [...newestPage.entries, ...olderPage.entries]) {
			expect(HUB_AUDIT_OPS).toContain(entry.op)
		}
	})

	it('never labels the previous page\'s rows with the next page number', async () => {
		let answerOlder: (response: Response) => void = () => {}
		routeFetch({
			'GET /api/v1/audit?limit=200': () => jsonResponse(newestPage),
			'GET /api/v1/audit?limit=200&before=c1': () => new Promise<Response>((resolve) => {
				answerOlder = resolve
			}),
		})

		render(<Audit />)
		expect(await screen.findByText('profiles.set')).toBeInTheDocument()
		expect(screen.getByText('Page 1')).toBeInTheDocument()
		expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()

		fireEvent.click(screen.getByRole('button', { name: /^older$/i }))

		// Page 2 is on its way: page 1's rows stay, still labelled page 1, in
		// a busy table under a progress bar.
		expect(screen.getByText('profiles.set')).toBeInTheDocument()
		expect(screen.getByText('Page 1')).toBeInTheDocument()
		expect(screen.queryByText('Page 2')).not.toBeInTheDocument()
		expect(screen.getByRole('progressbar')).toBeInTheDocument()
		expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'true')

		await act(async () => {
			answerOlder(jsonResponse(olderPage))
		})

		expect(screen.getByText('hosts.apply-profile')).toBeInTheDocument()
		expect(screen.queryByText('profiles.set')).not.toBeInTheDocument()
		expect(screen.getByText('Page 2')).toBeInTheDocument()
		expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
		expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'false')
	})
})
