import { AppBar, Box, Button, Container, Toolbar, Typography } from '@mui/material'
import { Outlet, useLocation, useNavigate } from 'react-router-dom'
import { content } from '../../content'
import { contentPhaseC } from '../../contentPhaseC'
import { contentPhaseD } from '../../contentPhaseD'
import { useAuth } from '../../hooks/useAuth'
import { layout } from '../../theme'
import { RouteErrorBoundary } from './RouteErrorBoundary'

export function Shell() {
  const { logout } = useAuth()
  const navigate = useNavigate()
  const { pathname } = useLocation()

  const handleLogout = () => {
    logout()
    navigate('/login')
  }

  return (
    <Box sx={{ minHeight: '100vh', display: 'flex', flexDirection: 'column' }}>
      <AppBar position="static" color="transparent" elevation={0} sx={{ borderBottom: '1px solid rgba(255,255,255,0.12)' }}>
        <Container maxWidth={false} sx={{ maxWidth: layout.maxWidth }}>
          <Toolbar disableGutters sx={{ justifyContent: 'space-between' }}>
            <Typography variant="h6" sx={{ cursor: 'pointer' }} onClick={() => navigate('/machines')}>
              {content.app.title}
            </Typography>
            <Box sx={{ display: 'flex', gap: 1, alignItems: 'center' }}>
              <Button color="inherit" size="small" onClick={() => navigate('/machines')}>
                {content.machines.title}
              </Button>
              <Button color="inherit" size="small" onClick={() => navigate('/profiles')}>
                {content.profiles.title}
              </Button>
              <Button color="inherit" size="small" onClick={() => navigate('/audit')}>
                {contentPhaseC.nav.audit}
              </Button>
              <Button color="inherit" size="small" onClick={() => navigate('/templates')}>
                {contentPhaseC.nav.templates}
              </Button>
              <Button color="inherit" size="small" onClick={() => navigate('/tokens')}>
                {contentPhaseD.nav.tokens}
              </Button>
              <Button color="inherit" size="small" onClick={() => navigate('/webhooks')}>
                {contentPhaseD.nav.webhooks}
              </Button>
              <Button color="inherit" size="small" onClick={handleLogout}>
                {content.common.logout}
              </Button>
            </Box>
          </Toolbar>
        </Container>
      </AppBar>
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