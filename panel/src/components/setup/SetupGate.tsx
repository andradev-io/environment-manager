import type { ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router-dom'
import { useAuth } from '../../hooks/useAuth'
import { SessionLoading } from '../layout/ProtectedRoute'

// SetupGate sits around every route: nothing renders until the session
// probe answers, and while the hub has no admin every route but /setup goes
// to /setup (design note 15.10).
export function SetupGate({ children }: { children: ReactNode }) {
  const { status, setupRequired } = useAuth()
  const { pathname } = useLocation()

  if (status === 'unknown') {
    return <SessionLoading />
  }
  if (setupRequired && pathname !== '/setup') {
    return <Navigate to="/setup" replace />
  }
  return <>{children}</>
}
