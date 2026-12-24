import { useState } from 'react'
import { Alert, Box, Button, Checkbox, FormControlLabel, Typography } from '@mui/material'
import { contentSetup } from '../../contentSetup'
import { CopyButton } from './CopyButton'
import type { StageError } from './useSetupFlow'
import { StageErrorAlert } from './StageErrorAlert'

interface CodesStageProps {
  // codes is null after a reload: the hub never sends a set twice.
  codes: string[] | null
  busy: boolean
  error: StageError | null
  onNewCodes: () => void
  onFinish: () => void
}

// CodesStage shows the recovery codes once, and finishes only after the
// person says they saved them. A new set (Show new codes) asks again.
export function CodesStage({ codes, busy, error, onNewCodes, onFinish }: CodesStageProps) {
  // Keyed by the set: a new set starts unchecked.
  const setKey = codes?.join(',') ?? ''
  const [savedFor, setSavedFor] = useState<string | null>(null)
  const saved = codes !== null && savedFor === setKey

  return (
    <Box>
      <Typography variant="body2" color="text.secondary">{contentSetup.codes.intro}</Typography>
      {codes === null ? (
        <Alert severity="info" sx={{ mt: 2 }}>{contentSetup.codes.notShown}</Alert>
      ) : (
        <>
          <Box
            component="ol"
            aria-label={contentSetup.codes.listLabel}
            sx={{ listStyle: 'none', p: 1.5, my: 2, border: 1, borderColor: 'divider', borderRadius: 1 }}
          >
            {codes.map((code) => (
              <Typography key={code} component="li" sx={{ fontFamily: 'inherit', py: 0.25 }}>{code}</Typography>
            ))}
          </Box>
          <CopyButton text={codes.join('\n')} label={contentSetup.codes.copyAll} />
          <FormControlLabel
            sx={{ mt: 1 }}
            control={<Checkbox checked={saved} onChange={(e) => setSavedFor(e.target.checked ? setKey : null)} />}
            label={contentSetup.codes.saved}
          />
        </>
      )}
      <StageErrorAlert error={error} />
      <Button
        fullWidth
        variant="contained"
        color="primary"
        size="large"
        disabled={!saved || busy}
        onClick={onFinish}
        sx={{ mt: 2 }}
      >
        {contentSetup.codes.finish}
      </Button>
      <Box sx={{ mt: 1.5, textAlign: 'center' }}>
        <Button variant="text" size="small" color="inherit" onClick={onNewCodes} disabled={busy} sx={{ opacity: 0.8 }}>
          {contentSetup.codes.newCodes}
        </Button>
      </Box>
    </Box>
  )
}
