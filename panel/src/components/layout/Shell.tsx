import { Box, Button, Container, Stack, Typography } from '@mui/material'
import type { SxProps, Theme } from '@mui/material'
import { Link as RouterLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { content } from '../../content'
import { contentPhaseC } from '../../contentPhaseC'
import { contentPhaseD } from '../../contentPhaseD'
import { contentConfigServers } from '../../contentConfigServers'
import { contentPhaseG } from '../../contentPhaseG'
import { useAuth } from '../../hooks/useAuth'
import { layout } from '../../theme'
import { RouteErrorBoundary } from './RouteErrorBoundary'

// NAV_ITEMS are the seven pages of the header, in this order.
const NAV_ITEMS: ReadonlyArray<{ to: string; label: string }> = [
  { to: '/machines', label: contentPhaseG.nav.machines },
  { to: '/profiles', label: contentPhaseG.nav.profiles },
  { to: '/audit', label: contentPhaseC.nav.audit },
  { to: '/templates', label: contentPhaseC.nav.templates },
  { to: '/config-servers', label: contentConfigServers.nav },
  { to: '/tokens', label: contentPhaseD.nav.tokens },
  { to: '/webhooks', label: contentPhaseD.nav.webhooks },
]

// focusRing is the visible keyboard focus of the wordmark, the pills and
// Logout; it is never removed.
const focusRing: SxProps<Theme> = {
  '&:focus-visible': { outline: '2px solid', outlineColor: 'primary.main', outlineOffset: '2px' },
}

// isCurrent lights a pill for its page and the pages under it
// (/machines/laptop lights Machines).
function isCurrent(pathname: string, to: string): boolean {
  return pathname === to || pathname.startsWith(to + '/')
}

// WordmarkText is "envmgr" with ".admin" in the accent colour, in the
// parent's font; its text is its accessible name, "envmgr.admin".
export function WordmarkText() {
  return (
    <>
      {contentPhaseG.wordmark.base}
      <Typography component="span" color="primary" sx={{ font: 'inherit' }}>
        {contentPhaseG.wordmark.accent}
      </Typography>
    </>
  )
}

const wordmarkSx: SxProps<Theme> = {
  fontWeight: 800,
  letterSpacing: '-0.01em',
  fontSize: '1.125rem',
  color: 'text.primary',
  textDecoration: 'none',
  whiteSpace: 'nowrap',
  gridArea: 'brand',
  borderRadius: 1,
  ...focusRing,
}

const pillSx: SxProps<Theme> = {
  borderRadius: 999,
  paddingInline: '14px',
  minHeight: 32,
  whiteSpace: 'nowrap',
  fontWeight: 600,
  flexShrink: 0,
  ...focusRing,
}

const inactivePillSx: SxProps<Theme> = {
  ...pillSx,
  borderColor: 'divider',
  color: 'text.secondary',
  '&:hover': { borderColor: 'primary.main', color: 'text.primary', bgcolor: 'transparent' },
}

const activePillSx: SxProps<Theme> = {
  ...pillSx,
  '&:hover': { bgcolor: 'primary.dark' },
}

function NavPill({ to, label, current }: { to: string; label: string; current: boolean }) {
  if (current) {
    return (
      <Button component={RouterLink} to={to} variant="contained" color="primary" size="small" aria-current="page" sx={activePillSx}>
        {label}
      </Button>
    )
  }
  return (
    <Button component={RouterLink} to={to} variant="outlined" color="inherit" size="small" sx={inactivePillSx}>
      {label}
    </Button>
  )
}

export function Shell() {
  const { logout, username } = useAuth()
  const navigate = useNavigate()
  const { pathname } = useLocation()

  // Logout ends the hub session, then the panel's, and shows the login page
  // (without a page to return to). A later 401 from any API call is handled
  // in one place, api/http.ts: it loads /login, whose session probe then
  // finds no session.
  const handleLogout = async () => {
    await logout()
    navigate('/login', { replace: true })
  }

  return (
    <Box sx={{ minHeight: '100vh', display: 'flex', flexDirection: 'column' }}>
      <Box
        component="header"
        sx={{ position: 'sticky', top: 0, zIndex: 20, bgcolor: 'background.default', borderBottom: 1, borderColor: 'divider' }}
      >
        {/* Each child is rendered once and placed by grid area: on a phone
            and on a narrow window the wordmark and the account share row 1
            and the nav takes row 2; from the lg width all three sit on one
            line. */}
        <Box
          sx={{
            maxWidth: layout.maxWidth,
            mx: 'auto',
            px: { xs: 2, sm: 3 },
            py: 1,
            display: 'grid',
            alignItems: 'center',
            columnGap: 2,
            rowGap: 0.5,
            gridTemplateColumns: { xs: '1fr auto', lg: 'auto 1fr auto' },
            gridTemplateAreas: { xs: '"brand account" "nav nav"', lg: '"brand nav account"' },
          }}
        >
          <Typography component={RouterLink} to="/machines" sx={wordmarkSx}>
            <WordmarkText />
          </Typography>
          <Stack
            component="nav"
            aria-label={contentPhaseG.navLabel}
            direction="row"
            sx={{ gap: 0.75, gridArea: 'nav', minWidth: 0, overflowX: 'auto', py: 0.5, px: 0.25, scrollbarWidth: 'thin', scrollbarColor: (theme) => `${theme.palette.text.disabled} transparent` }}
          >
            {NAV_ITEMS.map((item) => (
              <NavPill key={item.to} to={item.to} label={item.label} current={isCurrent(pathname, item.to)} />
            ))}
          </Stack>
          <Stack direction="row" sx={{ gridArea: 'account', justifySelf: 'end', alignItems: 'center', gap: 1.5, minWidth: 0 }}>
            {username && (
              // A long username is cut with an ellipsis, so the pills keep
              // their line; hovering shows all of it.
              <Typography variant="body2" color="text.secondary" noWrap title={contentPhaseG.signedInAs(username)} sx={{ maxWidth: '9.5rem' }}>
                {contentPhaseG.signedInAs(username)}
              </Typography>
            )}
            <Button variant="text" color="inherit" size="small" onClick={handleLogout} sx={{ opacity: 0.8, borderRadius: 999, ...focusRing }}>
              {content.common.logout}
            </Button>
          </Stack>
        </Box>
      </Box>
      <Container component="main" sx={{ flex: 1, py: 4, maxWidth: `${layout.maxWidth}px !important` }}>
        {/* A page that fails to render shows an error here; the bar above
            stays usable. Keyed by path: another page starts clean. */}
        <RouteErrorBoundary key={pathname}>
          <Outlet />
        </RouteErrorBoundary>
      </Container>
    </Box>
  )
}
