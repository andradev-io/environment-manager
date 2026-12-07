import { useState } from 'react'
import { Alert, Box, Button, Card, CardContent, TextField, Typography } from '@mui/material'
import { useNavigate } from 'react-router-dom'
import { content } from '../content'
import { useAuth } from '../hooks/useAuth'

export function Login() {
  const [password, setPassword] = useState('')
  const [totpCode, setTotpCode] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const { login } = useAuth()
  const navigate = useNavigate()

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError(null)
    setSubmitting(true)

    try {
      await login({ password, totpCode })
      navigate('/machines')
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