import { useState } from 'react'
import { Alert, Button, TextField, Typography } from '@mui/material'
import { contentSetup } from '../../contentSetup'
import type { StageError } from './useSetupFlow'
import { StageErrorAlert } from './StageErrorAlert'

interface CodeStageProps {
  loopback: boolean
  sessionEnded: boolean
  busy: boolean
  error: StageError | null
  onStart: (code: string) => void
}

// CodeStage asks for the setup code parent serve printed.
export function CodeStage({ loopback, sessionEnded, busy, error, onStart }: CodeStageProps) {
  const [code, setCode] = useState('')

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    onStart(code)
  }

  return (
    <form onSubmit={submit}>
      {sessionEnded && <Alert severity="info" sx={{ mb: 2 }}>{contentSetup.code.sessionEnded}</Alert>}
      {!loopback && <Alert severity="warning" sx={{ mb: 2 }}>{contentSetup.code.exposed}</Alert>}
      <Typography variant="body2" color="text.secondary">{contentSetup.code.intro}</Typography>
      <TextField
        autoFocus
        fullWidth
        label={contentSetup.code.label}
        autoComplete="off"
        value={code}
        onChange={(e) => setCode(e.target.value)}
        margin="normal"
        required
        slotProps={{ htmlInput: { spellCheck: false, autoCapitalize: 'none', autoCorrect: 'off', maxLength: 64 } }}
      />
      <StageErrorAlert error={error} />
      <Button type="submit" fullWidth variant="contained" color="primary" size="large" disabled={busy || code.trim() === ''} sx={{ mt: 3 }}>
        {contentSetup.code.submit}
      </Button>
    </form>
  )
}
