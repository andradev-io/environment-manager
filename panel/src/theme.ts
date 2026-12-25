import { createTheme } from '@mui/material/styles'

// Dark scheme copied from site/src/theme.ts; keep in step. theme.test.ts
// reads the site's file and fails when a checked token drifts. The panel is
// dark only (no scheme switch) and requests no web font: JetBrains Mono is
// used when the admin's machine has it, else the system monospace.

const ACCENT = '#b4b96b'
const DIVIDER = 'rgba(245,245,245,0.12)'

export const theme = createTheme({
  palette: {
    mode: 'dark',
    primary: { main: ACCENT, dark: '#8f9548', contrastText: '#121212' },
    secondary: { main: '#f5f5f5', contrastText: '#121212' },
    // Dark text on the filled info and error colours: MUI's default white
    // gives about 3.2:1 there, under WCAG AA's 4.5:1 (#121212: about 6:1).
    info: { main: '#4b9bb3', contrastText: '#121212' },
    success: { main: '#b3bb4b' },
    warning: { main: '#e5a530' },
    error: { main: '#ff4d4d', contrastText: '#121212' },
    background: { default: '#121212', paper: '#222222' },
    text: { primary: '#f5f5f5', secondary: '#a7a9a3' },
    divider: DIVIDER,
    grey: { 500: '#9e9e9e' },
  },
  typography: {
    fontFamily: '"JetBrains Mono", Consolas, ui-monospace, monospace',
    h1: { fontWeight: 800, textTransform: 'uppercase', letterSpacing: '-0.01em' },
    h2: { fontWeight: 800, textTransform: 'uppercase', letterSpacing: '-0.01em' },
    h3: { fontWeight: 700, textTransform: 'uppercase' },
    h4: { fontWeight: 700, textTransform: 'uppercase' },
    h5: { fontWeight: 700 },
    h6: { fontWeight: 700 },
    button: { textTransform: 'none', fontWeight: 600 },
  },
  shape: { borderRadius: 10 },
  components: {
    MuiPaper: {
      defaultProps: { elevation: 0 },
      styleOverrides: { root: { backgroundImage: 'none', border: `1px solid ${DIVIDER}` } },
    },
    MuiCard: { defaultProps: { elevation: 0 } },
    MuiButton: {
      defaultProps: { disableElevation: true },
      styleOverrides: { root: { borderRadius: 999, paddingInline: 18 } },
    },
    MuiChip: { styleOverrides: { root: { borderRadius: 999, fontWeight: 600 } } },
    MuiOutlinedInput: { styleOverrides: { root: { borderRadius: 15 } } },
    MuiAlert: { styleOverrides: { root: { borderRadius: 10 } } },
    // The dialog's paper is a Paper: it already has the border.
    MuiDialog: { styleOverrides: { paper: { borderRadius: 10 } } },
  },
})

// statusColors keeps online green: the olive success is too close to the
// accent of the active nav pill to tell apart in a status chip.
export const statusColors = {
  online: '#4caf50',
  offline: '#9e9e9e',
  locked: '#e5a530',
} as const

// layout.maxWidth is the site's width: the wordmark, seven pills and
// the account area fit on one line from the lg width.
export const layout = {
  maxWidth: 1100,
} as const
