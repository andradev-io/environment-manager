import { describe, it, expect } from 'vitest'
import { render } from '@testing-library/react'
import { expectUniqueControlNames } from './uniqueNames'

// The helper itself: it must see every kind of control a screen reader
// lists, password fields included, which have no ARIA role.

describe('expectUniqueControlNames', () => {
	it('fails when two buttons share a name', () => {
		render(
			<>
				<button type="button">Close</button>
				<button type="button">Close</button>
			</>,
		)

		expect(() => expectUniqueControlNames()).toThrow(/2 button controls named \\?"Close\\?"/)
	})

	it('fails when two password fields share a name', () => {
		render(
			<form>
				<label>
					Value
					<input type="password" />
				</label>
				<label>
					Value
					<input type="password" />
				</label>
			</form>,
		)

		expect(() => expectUniqueControlNames()).toThrow(/2 password controls named \\?"Value\\?"/)
	})

	it('passes password fields with names of their own, and leaves them without a role', () => {
		render(
			<form>
				<input type="password" aria-label="Value for API_URL" />
				<input type="password" aria-label="Value for DB_HOST" />
			</form>,
		)

		expectUniqueControlNames()
		for (const field of document.querySelectorAll('input')) {
			expect(field).not.toHaveAttribute('role')
		}
	})

	it('counts only the password fields assistive technology can reach', () => {
		// Behind an open dialog MUI hides the page with aria-hidden.
		render(
			<>
				<div aria-hidden="true">
					<input type="password" aria-label="Value" />
				</div>
				<input type="password" aria-label="Value" />
			</>,
		)

		expectUniqueControlNames()
	})

	it('accepts a password repeat the screen allows', () => {
		render(
			<>
				<input type="password" aria-label="Value" />
				<input type="password" aria-label="Value" />
			</>,
		)

		expectUniqueControlNames([{ role: 'password', name: 'Value', why: 'test' }])
	})
})
