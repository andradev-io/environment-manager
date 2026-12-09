import { useEffect, useEffectEvent, useState } from 'react'
import {
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { useReveal } from '../../hooks/useProfiles'

interface RevealDialogProps {
  open: boolean
  profile: string
  machine: string
  variable: string
  // visibleMs is how long a revealed value stays in the dialog: it then
  // closes itself (onClose) and drops the value, even if left open.
  visibleMs: number
  onClose: () => void
  onRevealed?: (value: string) => void
}

export function RevealDialog({ open, profile, machine, variable, visibleMs, onClose, onRevealed }: RevealDialogProps) {
  const [totpCode, setTotpCode] = useState('')
  const { value, loading, error, reveal, clear } = useReveal()

  const handleSubmit = async () => {
    // A code is good for one attempt: the hub claims its time step before
    // any work, so the field is cleared whatever the outcome.
    const code = totpCode
    setTotpCode('')
    await reveal({ profile, machine, variable, totpCode: code })
  }

  const handleClose = () => {
    setTotpCode('')
    clear()
    onClose()
  }

  // When value is revealed successfully, notify the parent once per value
  // (never from the render body: that is a side effect and re-triggers on
  // every re-render, including StrictMode double-invocation).
  useEffect(() => {
    if (value !== null && onRevealed) {
      onRevealed(value)
    }
  }, [value]) // eslint-disable-line react-hooks/exhaustive-deps

  // A revealed value leaves the screen visibleMs after its reveal, so it
  // does not stay on an unattended screen: the dialog closes as the page
  // masks the value again.
  const closeWhenExpired = useEffectEvent(handleClose)
  useEffect(() => {
    if (value === null) {
      return
    }
    const timer = window.setTimeout(() => closeWhenExpired(), visibleMs)
    return () => window.clearTimeout(timer)
  }, [value, visibleMs])

  return (
    <Dialog open={open} onClose={handleClose} maxWidth="xs" fullWidth>
      <DialogTitle>{content.reveal.title(variable)}</DialogTitle>
      <DialogContent>
        {value !== null ? (
          <Box sx={{ mt: 1 }}>
            <Typography
              component="code"
              sx={{
                display: 'block',
                p: 2,
                bgcolor: 'background.default',
                border: '1px solid rgba(255,255,255,0.12)',
                borderRadius: 1,
                fontFamily: '"JetBrains Mono", monospace',
                wordBreak: 'break-all',
              }}
            >
              {value}
            </Typography>
          </Box>
        ) : (
          <TextField
            autoFocus
            margin="dense"
            label={content.reveal.totpLabel}
            type="text"
            inputMode="numeric"
            fullWidth
            value={totpCode}
            onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
            disabled={loading}
            error={error !== null}
            helperText={error}
          />
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={handleClose} variant="outlined">
          {content.reveal.cancelButton}
        </Button>
        {value === null && (
          <Button onClick={handleSubmit} variant="contained" disabled={loading || totpCode.length !== 6}>
            {loading ? content.common.loading : content.reveal.confirmButton}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  )
}