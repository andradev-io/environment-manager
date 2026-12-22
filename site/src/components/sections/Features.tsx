import Box from '@mui/material/Box'
import Paper from '@mui/material/Paper'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { EXTRAS, FEATURES } from '../../content'
import { FeatureRow } from './FeatureRow'
import { useLang } from '../../lang'

/** The four recorded features, then the three that need a real desktop or two machines. */
export function Features() {
  const { lang, t } = useLang()
  return (
    <Box component="section" id="features" sx={{ py: 5, scrollMarginTop: 64 }}>
      <Typography variant="h3" sx={{ fontSize: 28 }}>{t.featuresTitle}</Typography>
      <Typography color="text.secondary" sx={{ fontSize: 14.5, mb: 2 }}>
        {t.featuresBody}
      </Typography>
      {FEATURES[lang].map((f, i) => (
        <FeatureRow key={f.id} feature={f} flip={i % 2 === 1} />
      ))}
      <Box sx={{ display: 'grid', gap: 2, mt: 2, gridTemplateColumns: { xs: '1fr', md: 'repeat(3, 1fr)' } }}>
        {EXTRAS[lang].map((e) => (
          <Paper key={e.title} sx={{ p: 2.5 }}>
            <Stack sx={{ gap: 0.75 }}>
              <Typography variant="h6" sx={{ fontSize: 16 }}>{e.title}</Typography>
              <Typography color="text.secondary" sx={{ fontSize: 14 }}>{e.body}</Typography>
            </Stack>
          </Paper>
        ))}
      </Box>
    </Box>
  )
}
