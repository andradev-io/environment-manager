import { expect } from 'vitest'
import { screen } from '@testing-library/react'

// Test helper: a screen reader lists a page's controls by role and name, so
// two buttons (or links, fields, checkboxes) that share a name on one screen
// cannot be told apart. expectUniqueControlNames checks the screen as it is
// rendered now.

// CONTROL_ROLES are the roles checked: buttons, links, the text field roles
// (a select TextField is a combobox) and checkboxes, radios and switches.
const CONTROL_ROLES = ['button', 'link', 'textbox', 'searchbox', 'spinbutton', 'combobox', 'checkbox', 'radio', 'switch'] as const

// PASSWORD names password fields in the check and its messages. A password
// field has no ARIA role, but a screen reader lists it with the other fields
// (as a protected one), so it is checked as a group of its own.
const PASSWORD = 'password'

// AllowedDuplicate is a repeated name a screen means to have; why says what
// tells the controls apart anyway (a row label, for one). role is one of
// CONTROL_ROLES, or 'password' for password fields.
export interface AllowedDuplicate {
	role: string
	name: string
	why: string
}

// controlNames lists the accessible name of every control of one role that
// assistive technology can reach and include accepts: controls behind an
// open dialog (which MUI hides with aria-hidden) do not count, as for a
// screen reader.
function controlNames(role: string, include: (element: HTMLElement) => boolean = () => true): string[] {
	const reachable = new Set<HTMLElement>(screen.queryAllByRole(role))
	const names: string[] = []
	// The name matcher sees each control's computed accessible name. It also
	// sees hidden controls (the name filter runs before the hidden one), so
	// only the reachable ones are kept.
	screen.queryAllByRole(role, {
		name: (name, element) => {
			if (element instanceof HTMLElement && reachable.has(element) && include(element)) {
				names.push(name)
			}
			return false
		},
	})
	return names
}

// passwordFieldNames lists the accessible names of the password fields that
// assistive technology can reach. The role queries cannot find a field
// without a role, so each password field gets the textbox role only while
// the names are read, through the same name computation as every other
// field, and loses it again before this returns.
function passwordFieldNames(): string[] {
	const fields = Array.from(document.querySelectorAll('input')).filter(
		(input) => input.type === 'password' && !input.hasAttribute('role'),
	)
	if (fields.length === 0) {
		return []
	}
	const tagged = new Set<HTMLElement>(fields)
	for (const field of fields) {
		field.setAttribute('role', 'textbox')
	}
	try {
		return controlNames('textbox', (element) => tagged.has(element))
	} finally {
		for (const field of fields) {
			field.removeAttribute('role')
		}
	}
}

// expectUniqueControlNames fails, listing them, when two controls of one role
// (or two password fields) share an accessible name on the screen, unless
// allowed names the repeat.
export function expectUniqueControlNames(allowed: readonly AllowedDuplicate[] = []) {
	const groups: [string, string[]][] = [
		...CONTROL_ROLES.map((role): [string, string[]] => [role, controlNames(role)]),
		[PASSWORD, passwordFieldNames()],
	]
	const duplicates: string[] = []
	for (const [role, names] of groups) {
		const counts = new Map<string, number>()
		for (const name of names) {
			counts.set(name, (counts.get(name) ?? 0) + 1)
		}
		for (const [name, count] of counts) {
			if (count > 1 && !allowed.some((a) => a.role === role && a.name === name)) {
				duplicates.push(`${count} ${role} controls named "${name}"`)
			}
		}
	}
	expect(duplicates).toEqual([])
}
