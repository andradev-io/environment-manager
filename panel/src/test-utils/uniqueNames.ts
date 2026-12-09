import { expect } from 'vitest'
import { screen } from '@testing-library/react'

// Test helper: a screen reader lists a page's controls by role and name, so
// two buttons (or links, fields, checkboxes) that share a name on one screen
// cannot be told apart. expectUniqueControlNames checks the screen as it is
// rendered now.

// CONTROL_ROLES are the roles checked: buttons, links, the text field roles
// (a select TextField is a combobox) and checkboxes, radios and switches.
const CONTROL_ROLES = ['button', 'link', 'textbox', 'searchbox', 'spinbutton', 'combobox', 'checkbox', 'radio', 'switch'] as const

// AllowedDuplicate is a repeated name a screen means to have; why says what
// tells the controls apart anyway (a row label, for one).
export interface AllowedDuplicate {
	role: string
	name: string
	why: string
}

// controlNames lists the accessible name of every control of one role that
// assistive technology can reach: controls behind an open dialog (which MUI
// hides with aria-hidden) do not count, as for a screen reader.
function controlNames(role: string): string[] {
	const reachable = new Set<HTMLElement>(screen.queryAllByRole(role))
	const names: string[] = []
	// The name matcher sees each control's computed accessible name. It also
	// sees hidden controls (the name filter runs before the hidden one), so
	// only the reachable ones are kept.
	screen.queryAllByRole(role, {
		name: (name, element) => {
			if (element instanceof HTMLElement && reachable.has(element)) {
				names.push(name)
			}
			return false
		},
	})
	return names
}

// expectUniqueControlNames fails, listing them, when two controls of one role
// share an accessible name on the screen, unless allowed names the repeat.
export function expectUniqueControlNames(allowed: readonly AllowedDuplicate[] = []) {
	const duplicates: string[] = []
	for (const role of CONTROL_ROLES) {
		const counts = new Map<string, number>()
		for (const name of controlNames(role)) {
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
