import { useState } from 'react'
import { Alert, Box, Button, Link, Stack, TextField, Typography } from '@mui/material'
import type { SetupTotpResponse } from '../../api/types'
import { contentSetup } from '../../contentSetup'
import { CopyButton } from './CopyButton'
import { QrMatrix } from './QrMatrix'
import type { StageError } from './useSetupFlow'
import { StageErrorAlert } from './StageErrorAlert'

interface VerifyStageProps {
  totp: SetupTotpResponse
  busy: boolean
  error: StageError | null
  onVerify: (totpCode: string) => void
  onBack: () => void
}

// groupsOfFour shows the base32 secret as an authenticator app asks for it.
function groupsOfFour(secret: string): string {
  return secret.match(/.{1,4}/g)?.join(' ') ?? secret
}

// otpauthLink is the URI as a link only when it is one: nothing else may
// become an href.
function otpauthLink(uri: string): string | undefined {
  return uri.startsWith('otpauth://totp/') ? uri : undefined
}

// VerifyStage shows the TOTP secret (QR, text, link) and asks for one code
// to prove the app has it.
export function VerifyStage({ totp, busy, error, onVerify, onBack }: VerifyStageProps) {
  const [code, setCode] = useState('')
  const href = otpauthLink(totp.otpauthURI)

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    onVerify(code)
  }

  return (
    <form onSubmit={submit}>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>{contentSetup.verify.intro}</Typography>
      <QrMatrix qr={totp.qr} />
      <Box sx={{ mt: 2 }}>
        <Typography variant="caption" color="text.secondary" component="p">{contentSetup.verify.secretLabel}</Typography>
        <Typography
          component="code"
          data-testid="totp-secret"
          sx={{ display: 'block', fontFamily: 'inherit', wordBreak: 'break-all', userSelect: 'all', py: 0.5 }}
        >
          {groupsOfFour(totp.totpSecret)}
        </Typography>
        <Stack direction="row" sx={{ alignItems: 'center', gap: 2, flexWrap: 'wrap', mt: 1 }}>
          <CopyButton text={totp.totpSecret} label={contentSetup.verify.copy} />
          {href && <Link href={href} variant="body2">{contentSetup.verify.openInApp}</Link>}
        </Stack>
      </Box>
      <Alert severity="info" sx={{ mt: 2 }}>{contentSetup.verify.rescanWarning}</Alert>
      <TextField
        fullWidth
        label={contentSetup.verify.codeLabel}
        autoComplete="one-time-code"
        value={code}
        onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
        margin="normal"
        required
        slotProps={{ htmlInput: { inputMode: 'numeric', maxLength: 6, pattern: '[0-9]{6}' } }}
      />
      <StageErrorAlert error={error} />
      <Stack direction="row" sx={{ gap: 1.5, mt: 3 }}>
        <Button variant="outlined" color="inherit" sx={{ borderColor: 'divider' }} onClick={onBack} disabled={busy}>
          {contentSetup.verify.back}
        </Button>
        <Button type="submit" variant="contained" color="primary" disabled={busy || code.length !== 6} sx={{ flex: 1 }}>
          {contentSetup.verify.submit}
        </Button>
      </Stack>
    </form>
  )
}
