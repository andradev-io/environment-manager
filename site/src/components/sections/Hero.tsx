import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { RELEASE, REPO } from '../../content'
import { Shot } from '../common/Shot'
import { useLang } from '../../lang'

/** Headline, the two calls to action and the profiles recording. */
export function Hero() {
  const { t } = useLang()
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
        {t.headline} <Typography component="span" variant="inherit" color="primary">{t.headlineAccent}</Typography>
      </Typography>
      <Typography color="text.secondary" sx={{ maxWidth: 680, fontSize: { xs: 15, md: 17 } }}>
        {t.lead}
      </Typography>
      <Stack direction="row" sx={{ gap: 1.5, flexWrap: 'wrap', justifyContent: 'center' }}>
        <Button variant="contained" href="#install">{t.installButton}</Button>
        <Button variant="outlined" color="inherit" href={REPO} target="_blank" rel="noopener noreferrer">
          {t.github}
        </Button>
      </Stack>
      <Shot file="profiles.gif" alt={t.heroAlt} eager sx={{ maxWidth: 880, mt: 2 }} />
    </Stack>
  )
}
