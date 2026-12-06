import { createTheme } from '@mui/material/styles'

const oliveLight = '#b4b96b'
const oliveDark = '#7d8233'

export const theme = createTheme({
  palette: {
    mode: 'dark',
    primary: {
      main: oliveLight,
      dark: oliveDark,
      contrastText: '#1a1a1a',
    },
    background: {
      default: '#121212',
      paper: '#1e1e1e',
    },
    text: {
      primary: '#e0e0e0',
      secondary: '#a0a0a0',
    },
    success: {
      main: '#4caf50',
    },
    grey: {
      500: '#9e9e9e',
    },
    warning: {
      main: '#ff9800',
    },
  },
  typography: {
    fontFamily: '"JetBrains Mono", monospace',
    h1: { fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em' },
    h2: { fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em' },
    h3: { fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em' },
    h4: { fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em' },
    h5: { fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em' },
    h6: { fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em' },
    button: { textTransform: 'uppercase', fontWeight: 700 },
  },
  shape: {
    borderRadius: 4,
  },
  components: {
    MuiCard: {
      styleOverrides: {
        root: {
          boxShadow: 'none',
          border: '1px solid rgba(255, 255, 255, 0.12)',
          backgroundImage: 'none',
        },
      },
    },
    MuiButton: {
      styleOverrides: {
        root: {
          borderRadius: 999,
        },
      },
    },
    MuiChip: {
      styleOverrides: {
        root: {
          borderRadius: 999,
        },
      },
    },
    MuiPaper: {
      styleOverrides: {
        root: {
          backgroundImage: 'none',
        },
      },
    },
  },
})

export const statusColors = {
  online: '#4caf50',
  offline: '#9e9e9e',
  locked: '#ff9800',
} as const

export const layout = {
  maxWidth: 960,
} as const