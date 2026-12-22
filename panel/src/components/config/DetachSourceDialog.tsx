import { Alert, Button, Dialog, DialogActions, DialogContent, DialogTitle, Typography } from '@mui/material'
import { contentConfig, configFailureText } from '../../contentConfig'
import { useConfigSource } from '../../hooks/useConfigSource'
import type { ConfigFailure, ConfigVersionSupport, DetachSourceResponse } from '../../api/phaseG'

interface DetachSourceDialogProps {
  machine: string
  profile: string
  versionSupport: ConfigVersionSupport
  onClose: () => void
  // onDetached hears the hub's answer; the dialog closes itself before.
  onDetached: (answer: DetachSourceResponse) => void
  // onFailed hears every failed detach (the card keeps lasting refusals).
  onFailed?: (failure: ConfigFailure) => void
}

// DetachSourceDialog asks before removing a profile's config-server source
// on one machine. Its local overrides stay. A failure keeps the dialog open
// with its text.
export function DetachSourceDialog({ machine, profile, versionSupport, onClose, onDetached, onFailed }: DetachSourceDialogProps) {
  const t = contentConfig.detach
  const { pending, failure, detach } = useConfigSource()

  const handleConfirm = async () => {
    const outcome = await detach(machine, profile)
    if (outcome === null) {
      return
    }
    if (outcome.ok) {
      onClose()
      onDetached(outcome.answer)
      return
    }
    onFailed?.(outcome.failure)
  }

  return (
    <Dialog open onClose={pending ? undefined : onClose} maxWidth="xs" fullWidth>
      <DialogTitle>{t.title}</DialogTitle>
      <DialogContent>
        {failure && (
          <Alert severity="error" sx={{ mb: 2 }}>
            {configFailureText(failure, versionSupport)}
          </Alert>
        )}
        <Typography variant="body2" color="text.secondary">
          {t.message(profile, machine)}
        </Typography>
      </DialogContent>
      <DialogActions>
        <Button variant="outlined" onClick={onClose} disabled={pending} autoFocus>
          {t.cancel}
        </Button>
        <Button variant="contained" color="error" onClick={() => void handleConfirm()} disabled={pending}>
          {t.confirm}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
