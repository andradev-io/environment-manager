import { useState } from 'react'
import { Button, TextField } from '@mui/material'
import { contentSetup } from '../../contentSetup'
import type { StageError } from './useSetupFlow'
import { StageErrorAlert } from './StageErrorAlert'

interface AccountStageProps {
  busy: boolean
  error: StageError | null
  onSubmit: (username: string, password: string) => void
}

// AccountStage asks for the admin's username and password. The hub checks
// both rules; the page only checks that the two passwords match.
export function AccountStage({ busy, error, onSubmit }: AccountStageProps) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const mismatch = confirm !== '' && confirm !== password

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    onSubmit(username, password)
  }

  return (
    <form onSubmit={submit}>
      <TextField
        autoFocus
        fullWidth
        label={contentSetup.account.usernameLabel}
        helperText={contentSetup.account.usernameHelp}
        autoComplete="username"
        value={username}
        onChange={(e) => setUsername(e.target.value)}
        margin="normal"
        required
        slotProps={{ htmlInput: { autoCapitalize: 'none', autoCorrect: 'off', spellCheck: false, maxLength: 32 } }}
      />
      <TextField
        fullWidth
        type="password"
        label={contentSetup.account.passwordLabel}
        autoComplete="new-password"
        value={password}
        onChange={(e) => setPassword(e.target.value)}
        margin="normal"
        required
      />
      <TextField
        fullWidth
        type="password"
        label={contentSetup.account.confirmLabel}
        autoComplete="new-password"
        value={confirm}
        onChange={(e) => setConfirm(e.target.value)}
        margin="normal"
        required
        error={mismatch}
        helperText={mismatch ? contentSetup.account.mismatch : undefined}
      />
      <StageErrorAlert error={error} />
      <Button
        type="submit"
        fullWidth
        variant="contained"
        color="primary"
        size="large"
        disabled={busy || !username || !password || confirm !== password}
        sx={{ mt: 3 }}
      >
        {contentSetup.account.submit}
      </Button>
    </form>
  )
}
