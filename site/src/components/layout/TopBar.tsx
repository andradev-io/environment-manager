import DarkModeIcon from '@mui/icons-material/DarkMode'
import GitHubIcon from '@mui/icons-material/GitHub'
import LightModeIcon from '@mui/icons-material/LightMode'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import IconButton from '@mui/material/IconButton'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { useColorScheme } from '@mui/material/styles'
import { REPO } from '../../content'

const LINKS = [
  { label: 'Install', href: '#install' },
  { label: 'Demo', href: '#demo' },
  { label: 'Features', href: '#features' },
  { label: 'How it works', href: '#how' },
]

/** Sticky header: brand, section anchors, GitHub and theme toggle. */
export function TopBar() {
  const { mode, systemMode, setMode } = useColorScheme()
  const dark = (mode === 'system' ? systemMode : mode) === 'dark'
  return (
    <Box
      component="header"
      sx={{ borderBottom: 1, borderColor: 'divider', bgcolor: 'background.default', position: 'sticky', top: 0, zIndex: 20 }}
    >
      <Stack direction="row" sx={{ maxWidth: 1100, mx: 'auto', px: { xs: 2, sm: 3 }, py: 1, gap: 2, alignItems: 'center' }}>
        <Typography component="a" href="#top" sx={{ fontWeight: 800, letterSpacing: '-0.01em', color: 'text.primary', textDecoration: 'none' }}>
          env<Typography component="span" color="primary" sx={{ fontWeight: 800 }}>mgr</Typography>
        </Typography>
        <Stack component="nav" aria-label="Sections" direction="row" sx={{ gap: 0.5, flex: 1, overflowX: 'auto' }}>
          {LINKS.map((l) => (
            <Button key={l.href} href={l.href} color="inherit" size="small" sx={{ whiteSpace: 'nowrap', opacity: 0.8 }}>
              {l.label}
            </Button>
          ))}
        </Stack>
        <IconButton component="a" href={REPO} target="_blank" rel="noopener noreferrer" aria-label="envmgr on GitHub">
          <GitHubIcon fontSize="small" />
        </IconButton>
        <IconButton aria-label={dark ? 'Switch to light mode' : 'Switch to dark mode'} onClick={() => setMode(dark ? 'light' : 'dark')}>
          {dark ? <LightModeIcon fontSize="small" /> : <DarkModeIcon fontSize="small" />}
        </IconButton>
      </Stack>
    </Box>
  )
}
