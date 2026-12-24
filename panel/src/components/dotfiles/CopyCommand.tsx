import { useState } from 'react'
import { Box, Button, Typography } from '@mui/material'
import { contentPhaseE } from '../../contentPhaseE'

type CopyState = 'idle' | 'copied' | 'failed'

// CopyCommand shows a command to run on the machine, with a Copy button that
// says whether copying worked (the clipboard can refuse: then the command is
// still there to select by hand).
export function CopyCommand({ command }: { command: string }) {
  const [state, setState] = useState<CopyState>('idle')

  const copy = async () => {
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error('clipboard unavailable')
      }
      await navigator.clipboard.writeText(command)
      setState('copied')
    } catch {
      setState('failed')
    }
  }

  return (
    <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, flexWrap: 'wrap', mt: 1 }}>
      <Typography
        component="code"
        sx={{
          fontFamily: '"JetBrains Mono", monospace',
          px: 1,
          py: 0.5,
          border: '1px solid rgba(255,255,255,0.12)',
          borderRadius: 1,
          userSelect: 'all',
        }}
      >
        {command}
      </Typography>
      <Button size="small" variant="outlined" onClick={() => void copy()}>
        {contentPhaseE.copy.button}
      </Button>
      {state === 'copied' && (
        <Typography variant="caption" color="success.main" role="status">{contentPhaseE.copy.copied}</Typography>
      )}
      {state === 'failed' && (
        <Typography variant="caption" color="error.main" role="status">{contentPhaseE.copy.failed}</Typography>
      )}
    </Box>
  )
}
