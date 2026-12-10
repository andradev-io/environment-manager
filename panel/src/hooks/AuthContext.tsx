import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { getSession, login as apiLogin, logout as apiLogout } from '../api/client'
import { SETUP_REQUIRED_EVENT } from '../api/session'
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
  // username is the signed-in admin's name, from the login answer or the
  // load probe (phase G); undefined when the hub named none.
  username?: string
  // setupRequired is set while the hub has no admin (the probe, or a later
  // 503 setup_required): every route then goes to /setup (phase G, G4).
  setupRequired: boolean
  // login rejects with the error the API call threw, unchanged (an ApiError
  // carries the status: 401 wrong credentials, 429 locked).
  login: (data: LoginRequest) => Promise<void>
  // logout ends the hub session, then the panel's; it never rejects.
  logout: () => Promise<void>
  // adoptSession takes the login session the setup's finish made: signed in
  // as username, setup no longer required, without a probe.
  adoptSession: (username: string) => void
  // leaveSetup is for the setup page when an admin exists after all (a 404,
  // a lost race, or a finish that asks for a sign-in): setup is no longer
  // required, so /login can show (a signed-in panel stays signed in).
  leaveSetup: () => void
}

export const AuthContext = createContext<AuthState | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus>('unknown')
  const [unreachable, setUnreachable] = useState(false)
  const [username, setUsername] = useState<string | undefined>(undefined)
  const [setupRequired, setSetupRequired] = useState(false)
  // A login, logout or setup answer that comes before the probe answers
  // wins: the probe's answer is from before it and is dropped.
  const decided = useRef(false)
  const probed = useRef(false)

  useEffect(() => {
    // Once per load, also under StrictMode's second effect run.
    if (probed.current) {
      return
    }
    probed.current = true
    void getSession().then(({ result, username: probedName }) => {
      if (decided.current) {
        return
      }
      setStatus(result === 'authenticated' ? 'authenticated' : 'unauthenticated')
      setUnreachable(result === 'unreachable')
      setSetupRequired(result === 'setup_required')
      setUsername(result === 'authenticated' ? probedName : undefined)
    })
  }, [])

  useEffect(() => {
    const onSetupRequired = () => {
      decided.current = true
      setUnreachable(false)
      setUsername(undefined)
      setSetupRequired(true)
      setStatus('unauthenticated')
    }
    window.addEventListener(SETUP_REQUIRED_EVENT, onSetupRequired)
    return () => window.removeEventListener(SETUP_REQUIRED_EVENT, onSetupRequired)
  }, [])

  const loginFn = useCallback(async (data: LoginRequest) => {
    let answeredName: string | undefined
    try {
      const answer = await apiLogin(data)
      answeredName = typeof answer?.username === 'string' && answer.username !== '' ? answer.username : undefined
    } catch (err) {
      setUsername(undefined)
      throw err
    }
    decided.current = true
    setUnreachable(false)
    setUsername(answeredName)
    setStatus('authenticated')
  }, [])

  const logout = useCallback(async () => {
    decided.current = true
    // Destroy the server session first; the panel's state is cleared
    // whatever the call answers.
    await apiLogout().catch(() => undefined)
    setUnreachable(false)
    setUsername(undefined)
    setStatus('unauthenticated')
  }, [])

  const adoptSession = useCallback((name: string) => {
    decided.current = true
    setUnreachable(false)
    setSetupRequired(false)
    setUsername(name)
    setStatus('authenticated')
  }, [])

  // While setup is required the panel is already signed out; a panel that
  // holds a valid session (someone opened /setup by hand) keeps it.
  const leaveSetup = useCallback(() => {
    decided.current = true
    setUnreachable(false)
    setSetupRequired(false)
    setStatus((prev) => (prev === 'unknown' ? 'unauthenticated' : prev))
  }, [])

  const value = useMemo(
    () => ({
      status,
      isAuthenticated: status === 'authenticated',
      unreachable,
      username,
      setupRequired,
      login: loginFn,
      logout,
      adoptSession,
      leaveSetup,
    }),
    [status, unreachable, username, setupRequired, loginFn, logout, adoptSession, leaveSetup],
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
