import CheckIcon from '@mui/icons-material/Check'
import ContentCopyIcon from '@mui/icons-material/ContentCopy'
import Box from '@mui/material/Box'
import IconButton from '@mui/material/IconButton'
import Tooltip from '@mui/material/Tooltip'
import { useClipboard } from '../../hooks/useClipboard'
import { useLang } from '../../lang'

interface Props {
  children: string
  /** Text put on the clipboard; defaults to `children` without comment lines. */
  copyText?: string
}

const withoutComments = (s: string) =>
  s
    .split('\n')
    .filter((l) => !l.startsWith('#'))
    .join('\n')
    .trim()

/** Monospace block for commands, with a copy button. */
export function CodeBlock({ children, copyText }: Props) {
  const { t } = useLang()
  const { copied, copy } = useClipboard()
  return (
    <Box sx={{ position: 'relative' }}>
      <Box
        component="pre"
        sx={{
          m: 0,
          p: 2,
          pr: 6,
          fontFamily: 'inherit',
          fontSize: 13.5,
          lineHeight: 1.7,
          overflow: 'auto',
          border: 1,
          borderColor: 'divider',
          borderRadius: '10px',
          bgcolor: 'background.paper',
        }}
      >
        {children}
      </Box>
      <Tooltip title={copied ? t.copied : t.copy}>
        <IconButton
          size="small"
          aria-label={t.copyLabel}
          onClick={() => void copy(copyText ?? withoutComments(children))}
          sx={{ position: 'absolute', top: 8, right: 8 }}
        >
          {copied ? <CheckIcon fontSize="small" /> : <ContentCopyIcon fontSize="small" />}
        </IconButton>
      </Tooltip>
    </Box>
  )
}
