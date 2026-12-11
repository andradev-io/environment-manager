import { useRef, useState } from 'react'
import { Alert, Box, Button, Typography } from '@mui/material'
import { content } from '../../content'

interface ShowOnceSecretProps {
  secret: string
}

type CopyState = 'idle' | 'copied' | 'failed'

// ShowOnceSecret shows a secret the hub returns exactly once (an API token,
// a webhook signing secret) with a Copy button that says whether copying
// worked. The clipboard can refuse (no permission, page not focused, no
// clipboard API at all): then the text is selected so Ctrl+C copies it, and
// a Select all button stays at hand.
export function ShowOnceSecret({ secret }: ShowOnceSecretProps) {
  const textRef = useRef<HTMLDivElement>(null)
  const [copyState, setCopyState] = useState<CopyState>('idle')

  const selectAll = () => {
    const node = textRef.current
    const selection = window.getSelection()
    if (!node || !selection) {
      return
    }
    const range = document.createRange()
    range.selectNodeContents(node)
    selection.removeAllRanges()
    selection.addRange(range)
  }

  const copy = async () => {
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error('clipboard unavailable')
      }
      await navigator.clipboard.writeText(secret)
      setCopyState('copied')
    } catch {
      setCopyState('failed')
      selectAll()
    }
  }

  return (
    <Box>
      <Box
        ref={textRef}
        sx={{
          fontFamily: '"JetBrains Mono", monospace',
          p: 1.5,
          border: '1px solid rgba(255,255,255,0.12)',
          borderRadius: 1,
          wordBreak: 'break-all',
          userSelect: 'all',
        }}
      >
        {secret}
      </Box>
      <Box sx={{ display: 'flex', gap: 1, alignItems: 'center', mt: 1 }}>
        <Button size="small" variant="outlined" onClick={() => void copy()}>
          {content.reveal.copyButton}
        </Button>
        <Button size="small" onClick={selectAll}>
          {content.copy.selectAll}
        </Button>
        {copyState === 'copied' && (
          <Typography variant="caption" color="success.main" role="status">
            {content.copy.copied}
          </Typography>
        )}
      </Box>
      {copyState === 'failed' && (
        <Alert severity="error" sx={{ mt: 1 }}>
          {content.copy.failed}
        </Alert>
      )}
    </Box>
  )
}
