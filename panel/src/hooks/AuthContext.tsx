import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { getSession, login as apiLogin, logout as apiLogout } from '../api/client'
import type { LoginRequest } from '../api/types'

// AuthStatus is what the panel knows about its session: 'unknown' until the
// probe of GET /api/v1/session answers when the panel loads, then
// 'authenticated' or 'unauthenticated'. The session itself lives on the hub
// (HttpOnly cookie); the panel only mirrors it.
export type AuthStatus = 'unknown' | 'authenticated' | 'unauthenticated'

export interface AuthState {
  status: AuthStatus
  isAuthenticated: boolean
  // unreachable is set when the load probe got no usable answer (network
  // error, 5xx): the panel then shows the login page with a fixed notice.
  unreachable: boolean
  login: (data: LoginRequest) => Promise<void>
  // logout ends the hub session, then the panel's; it never rejects.
  logout: () => Promise<void>
}

export const AuthContext = createContext<AuthState | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus>('unknown')
  const [unreachable, setUnreachable] = useState(false)
  // A login or logout that finishes before the probe answers wins: the
  // probe's answer is from before it and is dropped.
  const decided = useRef(false)
  const probed = useRef(false)

  useEffect(() => {
    // Once per load, also under StrictMode's second effect run.
    if (probed.current) {
      return
    }
    probed.current = true
    void getSession().then((result) => {
      if (decided.current) {
        return
      }
      setStatus(result === 'authenticated' ? 'authenticated' : 'unauthenticated')
      setUnreachable(result === 'unreachable')
    })
  }, [])

  const loginFn = useCallback(async (data: LoginRequest) => {
    // The hub's ApiError goes to the page as is: it reads the status (429).
    await apiLogin(data)
    decided.current = true
    setUnreachable(false)
    setStatus('authenticated')
  }, [])

  const logout = useCallback(async () => {
    decided.current = true
    // Destroy the server session first; the panel's state is cleared
    // whatever the call answers.
    await apiLogout().catch(() => undefined)
    setUnreachable(false)
    setStatus('unauthenticated')
  }, [])

  const value = useMemo(
    () => ({ status, isAuthenticated: status === 'authenticated', unreachable, login: loginFn, logout }),
    [status, unreachable, loginFn, logout],
  )

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext)
  if (!ctx) {
    throw new Error('useAuth must be used within an AuthProvider')
  }
  return ctx
}
