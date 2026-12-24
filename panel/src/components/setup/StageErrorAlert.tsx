import { Alert, Button } from '@mui/material'
import { contentSetup } from '../../contentSetup'
import type { StageError } from './useSetupFlow'

// StageErrorAlert shows a stage's error, with Try again when the refusal
// may simply be repeated.
export function StageErrorAlert({ error }: { error: StageError | null }) {
  if (!error) {
    return null
  }
  const action = error.retry ? (
    <Button color="inherit" size="small" onClick={error.retry}>{contentSetup.tryAgain}</Button>
  ) : undefined
  return (
    <Alert severity="error" sx={{ mt: 2 }} action={action}>
      {error.text}
    </Alert>
  )
}
