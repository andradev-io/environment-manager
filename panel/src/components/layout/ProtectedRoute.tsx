import { Box, CircularProgress, Typography } from '@mui/material'
import { Navigate, Outlet, useLocation } from 'react-router-dom'
import { content } from '../../content'
import { useAuth } from '../../hooks/useAuth'

// LoginRedirectState is what the login page is handed: the page that was
// asked for (from ProtectedRoute), so a sign-in lands there, or the notice
// the setup page leaves when the admin was created but the hub made no
// login session (phase G).
export interface LoginRedirectState {
  from?: string
  notice?: 'admin_created'
}

// SessionLoading is shown while the panel asks the hub whether its session
// is still valid (a moment on load).
export function SessionLoading() {
  return (
    <Box
      role="status"
      aria-live="polite"
      sx={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 2 }}
    >
      <CircularProgress size={24} aria-hidden="true" />
      <Typography>{content.common.loading}</Typography>
    </Box>
  )
}

export function ProtectedRoute() {
  const { status, setupRequired } = useAuth()
  const location = useLocation()

  if (status === 'unknown') {
    return <SessionLoading />
  }
  // A hub without an admin has nothing to sign in to: the setup page first.
  if (setupRequired) {
    return <Navigate to="/setup" replace />
  }
  if (status !== 'authenticated') {
    const state: LoginRedirectState = { from: location.pathname + location.search }
    return <Navigate to="/login" replace state={state} />
  }

  return <Outlet />
}
