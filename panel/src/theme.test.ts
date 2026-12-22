import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { getContrastRatio } from '@mui/material/styles'
import { theme } from './theme'

// The panel copies the site's dark scheme (decision G2-1): no package or
// import crosses between site/ and panel/, so this test reads the site's
// theme as text and fails when a checked token is no longer there.

function readRelative(path: string): string {
	return readFileSync(fileURLToPath(new URL(path, import.meta.url)), 'utf8')
}

interface CheckedToken {
	text: string
	// spaceless compares with every space removed (the divider rgba).
	spaceless?: boolean
}

// CHECKED_TOKENS are exactly the tokens of design note 3.1. Everything else
// in theme.ts is panel-only.
const CHECKED_TOKENS: readonly CheckedToken[] = [
	{ text: '#b4b96b' },
	{ text: '#8f9548' },
	{ text: '#121212' },
	{ text: '#222222' },
	{ text: '#f5f5f5' },
	{ text: '#a7a9a3' },
	{ text: 'rgba(245,245,245,0.12)', spaceless: true },
	{ text: '#b3bb4b' },
	{ text: '#e5a530' },
	{ text: '#ff4d4d' },
	{ text: '#4b9bb3' },
	{ text: 'borderRadius: 10' },
	{ text: 'borderRadius: 999' },
	{ text: 'borderRadius: 15' },
]

function escapeRegExp(text: string): string {
	return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

// containsWhole says whether source holds the token as a whole text: no
// identifier character before it and no digit, '.' or hex letter after it,
// so 'borderRadius: 15' is not found in 'borderRadius: 150' and '#121212'
// not in '#121212ff'.
function containsWhole(source: string, token: CheckedToken): boolean {
	const haystack = token.spaceless ? source.replace(/\s+/g, '') : source
	const pattern = new RegExp(`(?<![\\w$])${escapeRegExp(token.text)}(?![0-9a-fA-F.])`)
	return pattern.test(haystack)
}

function missingTokens(source: string): string[] {
	return CHECKED_TOKENS.filter((token) => !containsWhole(source, token)).map((token) => token.text)
}

describe('theme drift against site/src/theme.ts', () => {
	it('finds every checked token in the site theme', () => {
		const site = readRelative('../../site/src/theme.ts')
		expect(missingTokens(site)).toEqual([])
	})

	it('fails for a fixture that holds 15 only inside lineHeight: 1.15', () => {
		const fixture = readRelative('../../site/src/theme.ts').replace(/borderRadius: 15\b/g, 'borderRadius: 16') + '\nconst x = { lineHeight: 1.15 }\n'
		expect(missingTokens(fixture)).toEqual(['borderRadius: 15'])
	})

	it('does not take a longer number or colour for a checked token', () => {
		expect(containsWhole('borderRadius: 150', { text: 'borderRadius: 15' })).toBe(false)
		expect(containsWhole('borderRadius: 9990', { text: 'borderRadius: 999' })).toBe(false)
		expect(containsWhole("'#121212ff'", { text: '#121212' })).toBe(false)
		expect(containsWhole("divider: 'rgba(245, 245, 245, 0.12)'", { text: 'rgba(245,245,245,0.12)', spaceless: true })).toBe(true)
	})

	it('uses the same values in the panel theme', () => {
		const { palette, shape } = theme
		expect(palette.mode).toBe('dark')
		expect([palette.primary.main, palette.primary.dark, palette.primary.contrastText]).toEqual(['#b4b96b', '#8f9548', '#121212'])
		expect([palette.background.default, palette.background.paper]).toEqual(['#121212', '#222222'])
		expect([palette.text.primary, palette.text.secondary]).toEqual(['#f5f5f5', '#a7a9a3'])
		expect(palette.divider).toBe('rgba(245,245,245,0.12)')
		expect([palette.success.main, palette.warning.main, palette.error.main, palette.info.main]).toEqual(['#b3bb4b', '#e5a530', '#ff4d4d', '#4b9bb3'])
		expect(shape.borderRadius).toBe(10)
		expect(theme.components?.MuiButton?.styleOverrides?.root).toMatchObject({ borderRadius: 999 })
		expect(theme.components?.MuiChip?.styleOverrides?.root).toMatchObject({ borderRadius: 999 })
		expect(theme.components?.MuiOutlinedInput?.styleOverrides?.root).toMatchObject({ borderRadius: 15 })
	})
})

// contrast is the WCAG contrast ratio of two #rrggbb colours.
function contrast(a: string, b: string): number {
	const luminance = (hex: string) => {
		const [r, g, bl] = [1, 3, 5].map((i) => {
			const c = parseInt(hex.slice(i, i + 2), 16) / 255
			return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
		})
		return 0.2126 * r + 0.7152 * g + 0.0722 * bl
	}
	const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
	return (hi + 0.05) / (lo + 0.05)
}

// Gate review finding 3: a contained button, a filled chip or a filled
// alert puts contrastText on main; WCAG AA asks 4.5:1 for normal text.
describe('text on a filled colour', () => {
	it.each(['primary', 'secondary', 'error', 'warning', 'info', 'success'] as const)('keeps %s.contrastText at 4.5:1 or more on its main', (key) => {
		const { main, contrastText } = theme.palette[key]
		expect(getContrastRatio(contrastText, main)).toBeGreaterThanOrEqual(4.5)
	})
})

describe('header colour contrast (design note 3.7)', () => {
	it('keeps the pill and wordmark texts well above 7:1', () => {
		const { palette } = theme
		// Active pill text on its fill, inactive pill text and the accent on the page.
		expect(contrast(palette.primary.contrastText, palette.primary.main)).toBeGreaterThan(7)
		expect(contrast(palette.text.secondary, palette.background.default)).toBeGreaterThan(7)
		expect(contrast(palette.primary.main, palette.background.default)).toBeGreaterThan(7)
	})
})

describe('panel/index.html', () => {
	it('requests nothing from another host (no web font)', () => {
		const html = readRelative('../index.html')
		expect(html).not.toMatch(/https?:/i)
		expect(html).toContain('<title>envmgr admin</title>')
	})
})
