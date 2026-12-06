import { createContext, useCallback, useContext, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { login as apiLogin, logout as apiLogout } from '../api/client'
import type { LoginRequest } from '../api/types'

export interface AuthState {
 isAuthenticated: boolean
 csrfToken: string
 login: (data: LoginRequest) => Promise<void>
 logout: () => void
}

export const AuthContext = createContext<AuthState | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
 const [isAuthenticated, setIsAuthenticated] = useState(false)
 const [csrfToken, setCsrfToken] = useState('')

 const loginFn = useCallback(async (data: LoginRequest) => {
 const controller = new AbortController()
 try {
 const response = await apiLogin(data, controller.signal)
 setCsrfToken(response.csrfToken)
 setIsAuthenticated(true)
 } catch {
 setIsAuthenticated(false)
 setCsrfToken('')
 throw new Error('Login failed')
 }
 }, [])

 const logout = useCallback(() => {
 // Destroy the server session first; client state is cleared regardless.
 void apiLogout().catch(() => undefined)
 setIsAuthenticated(false)
 setCsrfToken('')
 }, [])

 const value = useMemo(
 () => ({ isAuthenticated, csrfToken, login: loginFn, logout }),
 [isAuthenticated, csrfToken, loginFn, logout],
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