import Box from '@mui/material/Box'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { HOW_SNIPPET } from '../../content'
import { CodeBlock } from '../common/CodeBlock'
import { useLang } from '../../lang'

/** Why `use` prints shell code instead of changing the shell directly. */
export function How() {
  const { t } = useLang()
  return (
    <Box component="section" id="how" sx={{ py: 5, scrollMarginTop: 64 }}>
      <Stack sx={{ gap: 2, maxWidth: 780, mx: 'auto' }}>
        <Typography variant="h3" sx={{ fontSize: 28 }}>{t.howTitle}</Typography>
        <Typography color="text.secondary" sx={{ fontSize: 14.5 }}>
          {t.howBody}
        </Typography>
        <CodeBlock>{HOW_SNIPPET}</CodeBlock>
      </Stack>
    </Box>
  )
}
