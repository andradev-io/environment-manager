import { useState } from 'react'
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
  Typography,
} from '@mui/material'
import { contentConfig, configFailureText } from '../../contentConfig'
import { useConfigSource } from '../../hooks/useConfigSource'
import type { ConfigFailure, ConfigVersionSupport } from '../../api/phaseG'
import type { AttachSourceResponse } from '../../api/types'
import { attachInputError, attachServerToSend, isProfileName } from './attachRules'

// The fields of a URL or name the admin types: no spell checker, autofill,
// autocorrect or capitalisation may change them.
const PLAIN_FIELD = {
  spellCheck: false,
  autoComplete: 'off',
  autoCorrect: 'off',
  autoCapitalize: 'none',
}

export interface AttachPrefill {
  server: string
  app: string
  env: string
}

interface AttachSourceDialogProps {
  machine: string
  // profile is the profile to attach to; null asks for a profile name (the
  // machine page's attach for a new profile, which the attach creates).
  profile: string | null
  // prefill is the current source, for Change source.
  prefill?: AttachPrefill
  versionSupport: ConfigVersionSupport
  onClose: () => void
  // onAttached hears the hub's answer for the profile attached to; the
  // dialog closes itself before.
  onAttached: (profile: string, answer: AttachSourceResponse) => void
  // onFailed hears every failed attach (the card keeps lasting refusals).
  onFailed?: (failure: ConfigFailure) => void
}

// AttachSourceDialog points a profile on one machine at a config-server
// source: server, app and env, checked here first in the hub's order with
// the hub's texts (a convenience; the hub decides), then sent with a TOTP
// code. Nothing is fetched now. A failed attempt keeps the dialog and the
// typed source; the code is cleared, since the hub claims its time step.
export function AttachSourceDialog({ machine, profile, prefill, versionSupport, onClose, onAttached, onFailed }: AttachSourceDialogProps) {
  const t = contentConfig.attach
  const [name, setName] = useState(profile ?? '')
  const [server, setServer] = useState(prefill?.server ?? '')
  const [app, setApp] = useState(prefill?.app ?? '')
  const [env, setEnv] = useState(prefill?.env ?? '')
  const [totpCode, setTotpCode] = useState('')
  const [inputError, setInputError] = useState<string | null>(null)
  const { pending, failure, attach } = useConfigSource()

  const handleSubmit = async () => {
    const target = profile ?? name
    const refusal = profile === null && !isProfileName(target) ? contentConfig.body.profileName : attachInputError({ server, app, env })
    setInputError(refusal)
    if (refusal !== null) {
      return
    }
    const code = totpCode
    setTotpCode('')
    const outcome = await attach(machine, target, { server: attachServerToSend(server), app, env, totpCode: code })
    if (outcome === null) {
      return
    }
    if (outcome.ok) {
      onClose()
      onAttached(target, outcome.answer)
      return
    }
    onFailed?.(outcome.failure)
  }

  const shownError = inputError ?? (failure ? configFailureText(failure, versionSupport) : null)
  const title = profile === null ? t.titleNew(machine) : t.title(profile, machine)

  return (
    <Dialog open onClose={pending ? undefined : onClose} maxWidth="sm" fullWidth>
      <DialogTitle>{title}</DialogTitle>
      <DialogContent>
        {shownError && (
          <Alert severity="error" sx={{ mb: 2 }}>
            {shownError}
          </Alert>
        )}
        {profile === null && (
          <TextField
            margin="dense"
            fullWidth
            label={t.profileLabel}
            helperText={t.profileHelper}
            value={name}
            onChange={(e) => setName(e.target.value)}
            disabled={pending}
            slotProps={{ htmlInput: PLAIN_FIELD }}
          />
        )}
        <TextField
          margin="dense"
          fullWidth
          label={t.serverLabel}
          placeholder={t.serverPlaceholder}
          value={server}
          onChange={(e) => setServer(e.target.value)}
          disabled={pending}
          slotProps={{ htmlInput: { ...PLAIN_FIELD, inputMode: 'url' } }}
        />
        <TextField
          margin="dense"
          fullWidth
          label={t.appLabel}
          value={app}
          onChange={(e) => setApp(e.target.value)}
          disabled={pending}
          slotProps={{ htmlInput: PLAIN_FIELD }}
        />
        <TextField
          margin="dense"
          fullWidth
          label={t.envLabel}
          value={env}
          onChange={(e) => setEnv(e.target.value)}
          disabled={pending}
          slotProps={{ htmlInput: PLAIN_FIELD }}
        />
        <TextField
          margin="dense"
          label={t.totpLabel}
          value={totpCode}
          onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
          disabled={pending}
          slotProps={{ htmlInput: { inputMode: 'numeric', autoComplete: 'one-time-code' } }}
          sx={{ maxWidth: 180 }}
        />
        <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>
          {t.noFetch}
        </Typography>
      </DialogContent>
      <DialogActions>
        <Button variant="outlined" onClick={onClose} disabled={pending}>
          {t.cancel}
        </Button>
        <Button variant="contained" onClick={() => void handleSubmit()} disabled={pending || totpCode.length !== 6}>
          {t.submit}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
