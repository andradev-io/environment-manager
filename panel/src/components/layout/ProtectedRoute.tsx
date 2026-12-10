import { Box, CircularProgress, Typography } from '@mui/material'
import { Navigate, Outlet, useLocation } from 'react-router-dom'
import { content } from '../../content'
import { useAuth } from '../../hooks/useAuth'

// LoginRedirectState is what ProtectedRoute hands the login page: the page
// that was asked for, so a sign-in lands there.
export interface LoginRedirectState {
  from: string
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
  const { status } = useAuth()
  const location = useLocation()

  if (status === 'unknown') {
    return <SessionLoading />
  }
  if (status !== 'authenticated') {
    const state: LoginRedirectState = { from: location.pathname + location.search }
    return <Navigate to="/login" replace state={state} />
  }

  return <Outlet />
}
