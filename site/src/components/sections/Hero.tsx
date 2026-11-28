import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { RELEASE, REPO } from '../../content'
import { Shot } from '../common/Shot'

/** Headline, the two calls to action and the profiles recording. */
export function Hero() {
  return (
    <Stack id="top" sx={{ alignItems: 'center', textAlign: 'center', pt: { xs: 5, md: 8 }, pb: 6, gap: 3 }}>
      <Chip
        component="a"
        clickable
        href={`${REPO}/releases/tag/v${RELEASE}`}
        target="_blank"
        rel="noopener noreferrer"
        variant="outlined"
        color="primary"
        size="small"
        label={`Beta · ${RELEASE}`}
      />
      <Typography variant="h1" sx={{ fontSize: { xs: 34, sm: 48, md: 60 }, maxWidth: 900 }}>
        One terminal tool for your <Typography component="span" variant="inherit" color="primary">environment</Typography>
      </Typography>
      <Typography color="text.secondary" sx={{ maxWidth: 680, fontSize: { xs: 15, md: 17 } }}>
        Named profiles of environment variables per shell session, a managed hosts-file block, your dotfiles, and other
        machines you control. No daemon, no shell plugin required.
      </Typography>
      <Stack direction="row" sx={{ gap: 1.5, flexWrap: 'wrap', justifyContent: 'center' }}>
        <Button variant="contained" href="#install">Install envmgr</Button>
        <Button variant="outlined" color="inherit" href={REPO} target="_blank" rel="noopener noreferrer">
          View on GitHub
        </Button>
      </Stack>
      <Shot file="profiles.gif" alt="Terminal recording: envmgr use dev sets a variable, envmgr deactivate restores it" eager sx={{ maxWidth: 880, mt: 2 }} />
    </Stack>
  )
}
