import { useState } from 'react'
import { Alert, Box, Button, Card, CardContent, TextField, Typography } from '@mui/material'
import { Navigate, useLocation } from 'react-router-dom'
import { ApiError } from '../api/http'
import { sessionContent } from '../api/session'
import type { LoginRequest } from '../api/types'
import type { LoginRedirectState } from '../components/layout/ProtectedRoute'
import { SessionLoading } from '../components/layout/ProtectedRoute'
import { WordmarkText } from '../components/layout/Shell'
import { content } from '../content'
import { contentPhaseG } from '../contentPhaseG'
import { useAuth } from '../hooks/useAuth'

const DEFAULT_PAGE = '/machines'

// RECOVERY_CODE is a recovery code as the hub compares it: 16 characters of
// the recovery alphabet (lower-case letters without i, l and o; digits 2-9).
const RECOVERY_CODE = /^[a-hjkmnp-z2-9]{16}$/

type SecondFactor = 'totp' | 'recovery'

// landingPage is where a signed-in panel goes from /login: the page that
// was asked for (handed over by ProtectedRoute), or the machine list. Only
// a path inside the panel is taken, never /login itself.
function landingPage(state: unknown): string {
  const from = (state as Partial<LoginRedirectState> | null)?.from
  if (typeof from !== 'string' || !from.startsWith('/') || from.startsWith('//') || from.startsWith('/login')) {
    return DEFAULT_PAGE
  }
  return from
}

function adminJustCreated(state: unknown): boolean {
  return (state as Partial<LoginRedirectState> | null)?.notice === 'admin_created'
}

// normalizeRecoveryCode takes a code as admin init prints it
// (abcd-efgh-ijkl-mnop), with spaces or in upper case, and gives the 16
// characters the hub compares exactly.
function normalizeRecoveryCode(input: string): string {
  return input.replace(/[-\s]/g, '').toLowerCase()
}

// loginFailureText names no part of the credentials: 429 (the account lock,
// or the hub's credential checks all busy) is "try again later", anything
// else the generic text.
function loginFailureText(err: unknown): string {
  return err instanceof ApiError && err.status === 429 ? content.login.errorLocked : content.login.errorGeneric
}

interface LoginFields {
  username: string
  password: string
  factor: SecondFactor
  totpCode: string
  recoveryCode: string
}

function canSubmit(f: LoginFields): boolean {
  if (!f.username || !f.password) {
    return false
  }
  if (f.factor === 'totp') {
    return /^\d{6}$/.test(f.totpCode)
  }
  return RECOVERY_CODE.test(normalizeRecoveryCode(f.recoveryCode))
}

function loginBody(f: LoginFields): LoginRequest {
  if (f.factor === 'totp') {
    return { username: f.username, password: f.password, totpCode: f.totpCode }
  }
  return { username: f.username, password: f.password, recoveryCode: normalizeRecoveryCode(f.recoveryCode) }
}

export function Login() {
  const [fields, setFields] = useState<LoginFields>({ username: '', password: '', factor: 'totp', totpCode: '', recoveryCode: '' })
  const [error, setError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const { status, unreachable, login } = useAuth()
  const location = useLocation()

  // A valid session (found by the load probe, or just made by signing in)
  // goes straight to the page that was asked for.
  if (status === 'authenticated') {
    return <Navigate to={landingPage(location.state)} replace />
  }
  if (status === 'unknown') {
    return <SessionLoading />
  }

  const update = (patch: Partial<LoginFields>) => setFields((prev) => ({ ...prev, ...patch }))

  // Switching the second factor clears both code fields.
  const switchFactor = () => {
    update({ factor: fields.factor === 'totp' ? 'recovery' : 'totp', totpCode: '', recoveryCode: '' })
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError(null)
    setSubmitting(true)
    try {
      await login(loginBody(fields))
    } catch (err) {
      setError(loginFailureText(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Box
      sx={{
        minHeight: '100vh',
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        bgcolor: 'background.default',
        p: 2,
      }}
    >
      <Box sx={{ textAlign: 'center', mb: 3 }}>
        <Typography component="h1" sx={{ fontSize: '1.75rem', fontWeight: 800, letterSpacing: '-0.01em' }}>
          <WordmarkText />
        </Typography>
        <Typography variant="body2" color="text.secondary">
          {contentPhaseG.login.subtitle}
        </Typography>
      </Box>
      <Card sx={{ width: '100%', maxWidth: 400, bgcolor: 'background.paper' }}>
        <CardContent sx={{ p: 4, '&:last-child': { pb: 4 } }}>
          {adminJustCreated(location.state) && (
            <Alert severity="success" sx={{ mb: 2 }}>
              {contentPhaseG.login.adminCreated}
            </Alert>
          )}
          {unreachable && (
            <Alert severity="warning" sx={{ mb: 2 }}>
              {sessionContent.unreachable}
            </Alert>
          )}

          <form onSubmit={handleSubmit}>
            <TextField
              autoFocus
              fullWidth
              label={contentPhaseG.login.usernameLabel}
              autoComplete="username"
              value={fields.username}
              onChange={(e) => update({ username: e.target.value })}
              margin="normal"
              required
              slotProps={{ htmlInput: { maxLength: 32, autoCapitalize: 'none', autoCorrect: 'off', spellCheck: false } }}
            />
            <TextField
              fullWidth
              type="password"
              label={content.login.passwordLabel}
              autoComplete="current-password"
              value={fields.password}
              onChange={(e) => update({ password: e.target.value })}
              margin="normal"
              required
            />
            {fields.factor === 'totp' ? (
              <TextField
                fullWidth
                type="text"
                label={content.login.totpLabel}
                autoComplete="one-time-code"
                value={fields.totpCode}
                onChange={(e) => update({ totpCode: e.target.value.replace(/\D/g, '').slice(0, 6) })}
                margin="normal"
                required
                slotProps={{ htmlInput: { inputMode: 'numeric', maxLength: 6, pattern: '[0-9]{6}' } }}
              />
            ) : (
              <TextField
                fullWidth
                type="text"
                label={contentPhaseG.login.recoveryLabel}
                autoComplete="off"
                value={fields.recoveryCode}
                onChange={(e) => update({ recoveryCode: e.target.value.slice(0, 19) })}
                margin="normal"
                required
                slotProps={{ htmlInput: { maxLength: 19, spellCheck: false, autoCapitalize: 'none' } }}
              />
            )}
            <Button variant="text" size="small" color="inherit" onClick={switchFactor} sx={{ mt: 0.5, opacity: 0.8 }}>
              {fields.factor === 'totp' ? contentPhaseG.login.useRecovery : contentPhaseG.login.useTotp}
            </Button>

            {error && (
              <Alert severity="error" sx={{ mt: 2 }}>
                {error}
              </Alert>
            )}

            <Button
              type="submit"
              fullWidth
              variant="contained"
              color="primary"
              size="large"
              disabled={submitting || !canSubmit(fields)}
              sx={{ mt: 3 }}
            >
              {submitting ? content.common.loading : content.login.submitButton}
            </Button>
          </form>
        </CardContent>
      </Card>
    </Box>
  )
}
