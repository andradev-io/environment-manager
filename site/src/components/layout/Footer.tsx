import Box from '@mui/material/Box'
import Link from '@mui/material/Link'
import Stack from '@mui/material/Stack'
import { REPO } from '../../content'

const OPEN = { target: '_blank', rel: 'noopener noreferrer' } as const

const LINKS = [
  { label: 'Source', href: REPO },
  { label: 'Releases', href: `${REPO}/releases` },
  { label: 'Docs', href: `${REPO}#quick-start` },
  { label: 'Report an issue', href: `${REPO}/issues` },
  { label: 'License', href: `${REPO}/blob/main/LICENSE` },
]

/** Page footer: where the code, releases and docs live. */
export function Footer() {
  return (
    <Box component="footer" sx={{ borderTop: 1, borderColor: 'divider', mt: 4 }}>
      <Stack direction="row" sx={{ maxWidth: 1100, mx: 'auto', px: { xs: 2, sm: 3 }, py: 2.5, flexWrap: 'wrap', columnGap: 2.5, rowGap: 0.5 }}>
        {LINKS.map((l) => (
          <Link key={l.href} href={l.href} {...OPEN} variant="body2" color="text.secondary" underline="hover">
            {l.label}
          </Link>
        ))}
      </Stack>
    </Box>
  )
}
