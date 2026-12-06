import { useState } from 'react'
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
  machine: string
  variable: string
  onClose: () => void
  onRevealed?: (value: string) => void
}

export function RevealDialog({ open, machine, variable, onClose, onRevealed }: RevealDialogProps) {
  const [totpCode, setTotpCode] = useState('')
  const { value, loading, error, reveal, clear } = useReveal()

  const handleSubmit = async () => {
    await reveal({ machine, variable, totpCode })
  }

  const handleClose = () => {
    setTotpCode('')
    clear()
    onClose()
  }

  // When value is revealed successfully, notify parent
  if (value !== null && onRevealed) {
    onRevealed(value)
  }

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
            helperText={error === 'invalid TOTP code' ? content.reveal.errorInvalidTotp : error}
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