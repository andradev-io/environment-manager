import { useState } from 'react'
import { Button, Stack, Typography } from '@mui/material'
import { contentSetup } from '../../contentSetup'

type CopyState = 'idle' | 'copied' | 'failed'

interface CopyButtonProps {
  text: string
  label: string
}

// CopyButton copies text to the clipboard and says whether it worked (the
// clipboard can refuse: then the text on screen is selected by hand).
export function CopyButton({ text, label }: CopyButtonProps) {
  const [state, setState] = useState<CopyState>('idle')

  const copy = async () => {
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error('clipboard unavailable')
      }
      await navigator.clipboard.writeText(text)
      setState('copied')
    } catch {
      setState('failed')
    }
  }

  return (
    <Stack direction="row" sx={{ alignItems: 'center', gap: 1, flexWrap: 'wrap' }}>
      <Button size="small" variant="outlined" color="inherit" sx={{ borderColor: 'divider' }} onClick={() => void copy()}>
        {label}
      </Button>
      {state === 'copied' && (
        <Typography variant="caption" color="success.main" role="status">{contentSetup.verify.copied}</Typography>
      )}
      {state === 'failed' && (
        <Typography variant="caption" color="error.main" role="status">{contentSetup.verify.copyFailed}</Typography>
      )}
    </Stack>
  )
}
