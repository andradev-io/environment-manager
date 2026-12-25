import { useState } from 'react'
import {
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { removeGrant } from '../../api/client'
import type { RemoveGrantResponse } from '../../api/types'
import { errorText } from './errorText'

interface RemoveGrantDialogProps {
  open: boolean
  machine: string
  cap: string
  // role and caps are the machine's now: the warning gives the steps that
  // grant them all again.
  role: string
  caps: readonly string[]
  onClose: () => void
  // onRemoved hears the hub's answer (for packages: what it cancelled).
  onRemoved?: (answer: RemoveGrantResponse) => void
}

// RemoveGrantDialog removes one capability grant from a machine (phase C7).
// Remove-only: there is no add-grant API, so a lost invite grant comes back
// only by revoking the machine, inviting it again and joining again, and the
// dotfiles and packages allowances only by `envmgr agent allow
// dotfiles|packages` on the machine (the warning gives the commands). A
// 6-digit TOTP re-check is required, like reveal. The hub's answer goes to
// onRemoved: for packages it says what was cancelled.
export function RemoveGrantDialog({ open, machine, cap, role, caps, onClose, onRemoved }: RemoveGrantDialogProps) {
  const [totpCode, setTotpCode] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const handleSubmit = async () => {
    // A code is good for one attempt: the hub claims its time step before
    // any work. The dialog stays mounted between uses, so the field is
    // cleared now, or a reopened dialog would offer the spent code again.
    const code = totpCode
    setTotpCode('')
    setLoading(true)
    setError(null)
    try {
      const answer = await removeGrant(machine, cap, code)
      setLoading(false)
      onRemoved?.(answer)
      onClose()
    } catch (err) {
      setLoading(false)
      setError(errorText(err))
    }
  }

  // Removing a grant can take up to a minute (packages: the hub cancels the
  // open request first). The dialog stays open until the answer: closed, the
  // removal would still go on, and its answer would land in the next dialog.
  const handleClose = () => {
    if (loading) return
    setTotpCode('')
    setError(null)
    onClose()
  }

  return (
    <Dialog open={open} onClose={handleClose} maxWidth="xs" fullWidth>
      <DialogTitle>{content.grants.removeDialogTitle(machine, cap)}</DialogTitle>
      <DialogContent>
        <Typography variant="body2" color="text.secondary" sx={{ mt: 0.5 }}>
          {content.grants.removeWarning(machine, cap, role, caps)}
        </Typography>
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
          helperText={error ?? undefined}
        />
      </DialogContent>
      <DialogActions>
        <Button onClick={handleClose} variant="outlined" disabled={loading}>
          {content.writes.cancelButton}
        </Button>
        <Button
          onClick={handleSubmit}
          variant="contained"
          disabled={loading || totpCode.length !== 6}
        >
          {loading ? content.common.loading : content.grants.removeButton}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
