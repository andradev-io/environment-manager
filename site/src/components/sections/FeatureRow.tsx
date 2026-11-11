import Box from '@mui/material/Box'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import type { Feature } from '../../content'
import { Shot } from '../common/Shot'

/** One feature: copy on one side, its recording on the other (alternating, stacked on a phone). */
export function FeatureRow({ feature, flip }: { feature: Feature; flip: boolean }) {
  return (
    <Box
      sx={{
        display: 'grid',
        gap: { xs: 2, md: 4 },
        alignItems: 'center',
        py: 3,
        gridTemplateColumns: { xs: '1fr', md: flip ? '1.3fr 1fr' : '1fr 1.3fr' },
      }}
    >
      <Stack sx={{ gap: 1, order: { xs: 0, md: flip ? 2 : 0 } }}>
        <Typography variant="h4" sx={{ fontSize: 22 }}>{feature.title}</Typography>
        <Typography color="text.secondary" sx={{ fontSize: 14.5 }}>{feature.body}</Typography>
        <Box component="ul" sx={{ m: 0, pl: 2.5, color: 'text.secondary', fontSize: 14 }}>
          {feature.bullets.map((b) => (
            <li key={b}>{b}</li>
          ))}
        </Box>
      </Stack>
      <Shot file={feature.media} alt={feature.alt} />
    </Box>
  )
}
