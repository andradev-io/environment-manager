import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import { RouteErrorBoundary } from './RouteErrorBoundary'

let shouldThrow = true

function Flaky() {
	if (shouldThrow) {
		throw new TypeError("Cannot read properties of undefined (reading 'filter')")
	}
	return <p>page content</p>
}

describe('RouteErrorBoundary', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		shouldThrow = true
	})

	it('keeps a page render error inside the page, with Retry', () => {
		// React reports the caught error on the console; keep the run quiet.
		vi.spyOn(console, 'error').mockImplementation(() => {})

		render(
			<div>
				<nav>navigation</nav>
				<RouteErrorBoundary>
					<Flaky />
				</RouteErrorBoundary>
			</div>,
		)

		expect(screen.getByText('navigation')).toBeInTheDocument()
		expect(screen.getByText(/This page failed to show/)).toBeInTheDocument()

		shouldThrow = false
		fireEvent.click(screen.getByRole('button', { name: /retry/i }))

		expect(screen.getByText('page content')).toBeInTheDocument()
	})
})
