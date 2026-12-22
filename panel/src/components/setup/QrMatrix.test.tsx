import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QrMatrix } from './QrMatrix'

// fixtureRows makes a 21x21 matrix (version 1's size) with an irregular
// pattern, so runs of several dark modules and single ones both occur.
function fixtureRows(size = 21): string[] {
	return Array.from({ length: size }, (_, y) =>
		Array.from({ length: size }, (_, x) => ((x * 7 + y * 3 + x * y) % 5 < 2 ? '1' : '0')).join(''),
	)
}

// darkCells reads the SVG path back into the set of dark modules it draws.
function darkCells(d: string): Set<string> {
	const cells = new Set<string>()
	for (const m of d.matchAll(/M(\d+) (\d+)h(\d+)v1h-(\d+)z/g)) {
		const [x, y, len] = [Number(m[1]), Number(m[2]), Number(m[3])]
		expect(Number(m[4])).toBe(len)
		for (let i = 0; i < len; i++) {
			cells.add(`${x + i},${y}`)
		}
	}
	return cells
}

describe('QrMatrix', () => {
	it('draws size + 8 modules on a white square with the dark modules where the rows say', () => {
		const rows = fixtureRows()
		render(<QrMatrix qr={{ size: 21, rows }} />)

		const svg = screen.getByRole('img', { name: 'QR code for your authenticator app' })
		expect(svg.getAttribute('viewBox')).toBe('0 0 29 29')
		expect(svg.getAttribute('shape-rendering')).toBe('crispEdges')
		expect(Number(svg.getAttribute('width'))).toBeGreaterThanOrEqual(240)
		expect(Number(svg.getAttribute('width')) % 29).toBe(0)

		const rect = svg.querySelector('rect')
		expect(rect?.getAttribute('fill')).toBe('#ffffff')
		expect([rect?.getAttribute('width'), rect?.getAttribute('height')]).toEqual(['29', '29'])

		const path = svg.querySelector('path')
		expect(path?.getAttribute('fill')).toBe('#000000')
		const want = new Set<string>()
		rows.forEach((row, y) => [...row].forEach((c, x) => {
			if (c === '1') {
				want.add(`${x + 4},${y + 4}`)
			}
		}))
		expect(darkCells(path?.getAttribute('d') ?? '')).toEqual(want)
	})

	it.each([
		['a size that is not the row count', { size: 21, rows: fixtureRows().slice(1) }],
		['a row of another length', { size: 21, rows: [...fixtureRows().slice(1), '0101'] }],
		['a character other than 0 and 1', { size: 21, rows: [...fixtureRows().slice(1), '2'.repeat(21)] }],
		['a size below version 1', { size: 3, rows: ['101', '010', '101'] }],
	])('shows a notice instead of a wrong drawing for %s', (_what, qr) => {
		render(<QrMatrix qr={qr} />)

		expect(screen.queryByRole('img')).not.toBeInTheDocument()
		expect(screen.getByText(/could not be drawn/)).toBeInTheDocument()
	})
})
