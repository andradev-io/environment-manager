import DarkModeIcon from '@mui/icons-material/DarkMode'
import GitHubIcon from '@mui/icons-material/GitHub'
import LightModeIcon from '@mui/icons-material/LightMode'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import IconButton from '@mui/material/IconButton'
import Stack from '@mui/material/Stack'
import ToggleButton from '@mui/material/ToggleButton'
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup'
import Typography from '@mui/material/Typography'
import { useColorScheme } from '@mui/material/styles'
import { LANGS, REPO } from '../../content'
import type { Lang } from '../../content'
import { useLang } from '../../lang'

const SECTIONS = ['install', 'demo', 'features', 'how'] as const

/** Sticky header: brand, section anchors, language, GitHub and theme toggle. */
export function TopBar() {
  const { lang, setLang, t } = useLang()
  const { mode, systemMode, setMode } = useColorScheme()
  const dark = (mode === 'system' ? systemMode : mode) === 'dark'
  return (
    <Box
      component="header"
      sx={{ borderBottom: 1, borderColor: 'divider', bgcolor: 'background.default', position: 'sticky', top: 0, zIndex: 20 }}
    >
      <Stack direction="row" sx={{ maxWidth: 1100, mx: 'auto', px: { xs: 2, sm: 3 }, py: 1, gap: { xs: 0.5, sm: 2 }, alignItems: 'center' }}>
        <Typography component="a" href="#top" sx={{ fontWeight: 800, letterSpacing: '-0.01em', color: 'text.primary', textDecoration: 'none' }}>
          env<Typography component="span" color="primary" sx={{ fontWeight: 800 }}>mgr</Typography>
        </Typography>
        <Stack component="nav" aria-label={t.sections} direction="row" sx={{ gap: 0.5, flex: 1, overflowX: 'auto' }}>
          {SECTIONS.map((id) => (
            <Button key={id} href={`#${id}`} color="inherit" size="small" sx={{ whiteSpace: 'nowrap', opacity: 0.8 }}>
              {t.nav[id]}
            </Button>
          ))}
        </Stack>
        <ToggleButtonGroup exclusive size="small" value={lang} onChange={(_, v: Lang | null) => v && setLang(v)} aria-label={t.language}>
          {LANGS.map((l) => (
            <ToggleButton key={l.id} value={l.id} lang={l.htmlLang} aria-label={l.label} title={l.label} sx={{ px: 1, py: 0.25 }}>
              {l.short}
            </ToggleButton>
          ))}
        </ToggleButtonGroup>
        <IconButton component="a" href={REPO} target="_blank" rel="noopener noreferrer" aria-label={t.onGitHub}>
          <GitHubIcon fontSize="small" />
        </IconButton>
        <IconButton aria-label={dark ? t.toLight : t.toDark} onClick={() => setMode(dark ? 'light' : 'dark')}>
          {dark ? <LightModeIcon fontSize="small" /> : <DarkModeIcon fontSize="small" />}
        </IconButton>
      </Stack>
    </Box>
  )
}
