import Box from '@mui/material/Box'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { HOW_SNIPPET } from '../../content'
import { CodeBlock } from '../common/CodeBlock'

/** Why `use` prints shell code instead of changing the shell directly. */
export function How() {
  return (
    <Box component="section" id="how" sx={{ py: 5, scrollMarginTop: 64 }}>
      <Stack sx={{ gap: 2, maxWidth: 780, mx: 'auto' }}>
        <Typography variant="h3" sx={{ fontSize: 28 }}>Why it prints shell code</Typography>
        <Typography color="text.secondary" sx={{ fontSize: 14.5 }}>
          A program cannot change its parent shell's environment. So use and deactivate print code for the shell to
          evaluate, the way direnv does. Messages go to stderr; if anything fails, stdout stays empty and nothing is
          evaluated.
        </Typography>
        <CodeBlock>{HOW_SNIPPET}</CodeBlock>
      </Stack>
    </Box>
  )
}
