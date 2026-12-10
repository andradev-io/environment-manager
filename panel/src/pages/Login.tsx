import { useState } from 'react'
import { Alert, Box, Button, Card, CardContent, TextField, Typography } from '@mui/material'
import { Navigate, useLocation } from 'react-router-dom'
import { sessionContent } from '../api/session'
import type { LoginRedirectState } from '../components/layout/ProtectedRoute'
import { SessionLoading } from '../components/layout/ProtectedRoute'
import { content } from '../content'
import { useAuth } from '../hooks/useAuth'

const DEFAULT_PAGE = '/machines'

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

export function Login() {
  const [password, setPassword] = useState('')
  const [totpCode, setTotpCode] = useState('')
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

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError(null)
    setSubmitting(true)

    try {
      await login({ password, totpCode })
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err)
      if (message.includes('locked') || message.includes('429')) {
        setError(content.login.errorLocked)
      } else {
        setError(content.login.errorGeneric)
      }
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Box
      sx={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        p: 2,
      }}
    >
      <Card sx={{ width: '100%', maxWidth: 400 }}>
        <CardContent sx={{ p: 4 }}>
          <Typography variant="h5" align="center" gutterBottom sx={{ mb: 3 }}>
            {content.login.title}
          </Typography>

          {unreachable && (
            <Alert severity="warning" sx={{ mb: 2 }}>
              {sessionContent.unreachable}
            </Alert>
          )}

          <form onSubmit={handleSubmit}>
            <TextField
              autoFocus
              fullWidth
              type="password"
              label={content.login.passwordLabel}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              margin="normal"
              required
            />
            <TextField
              fullWidth
              type="text"
              inputMode="numeric"
              label={content.login.totpLabel}
              value={totpCode}
              onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
              margin="normal"
              required
              slotProps={{ htmlInput: { maxLength: 6, pattern: '[0-9]{6}' } }}
            />

            {error && (
              <Alert severity="error" sx={{ mt: 2 }}>
                {error}
              </Alert>
            )}

            <Button
              type="submit"
              fullWidth
              variant="contained"
              size="large"
              disabled={submitting || !password || totpCode.length !== 6}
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