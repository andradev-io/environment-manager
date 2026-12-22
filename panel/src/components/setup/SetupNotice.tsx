import { Alert, Button, Stack } from '@mui/material'
import { contentSetup } from '../../contentSetup'

export type SetupNoticeKind = 'expired' | 'disabled' | 'off' | 'adminExists' | 'failed'

interface SetupNoticeProps {
  kind: SetupNoticeKind
  onSignIn: () => void
  onRetry: () => void
}

const TEXTS: Readonly<Record<SetupNoticeKind, string>> = {
  expired: contentSetup.refusal.expired,
  disabled: contentSetup.refusal.disabled,
  off: contentSetup.refusal.off,
  adminExists: contentSetup.refusal.adminExists,
  failed: contentSetup.refusal.failed,
}

// SetupNotice is a page the setup cannot go on from: setup closed (expired,
// disabled, off), an admin that exists (with Sign in), or a hub that gave
// no usable answer (with Try again).
export function SetupNotice({ kind, onSignIn, onRetry }: SetupNoticeProps) {
  const severity = kind === 'adminExists' || kind === 'failed' ? 'error' : 'warning'
  return (
    <Stack sx={{ gap: 2 }}>
      <Alert severity={severity}>{TEXTS[kind]}</Alert>
      {kind === 'adminExists' && (
        <Button variant="contained" color="primary" onClick={onSignIn}>{contentSetup.signIn}</Button>
      )}
      {kind === 'failed' && (
        <Button variant="outlined" color="inherit" sx={{ borderColor: 'divider' }} onClick={onRetry}>{contentSetup.tryAgain}</Button>
      )}
    </Stack>
  )
}
