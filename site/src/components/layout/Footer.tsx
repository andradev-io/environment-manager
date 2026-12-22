import Box from '@mui/material/Box'
import Link from '@mui/material/Link'
import Stack from '@mui/material/Stack'
import { REPO } from '../../content'
import { useLang } from '../../lang'

const OPEN = { target: '_blank', rel: 'noopener noreferrer' } as const

const LINKS = [
  { id: 'source', href: REPO },
  { id: 'releases', href: `${REPO}/releases` },
  { id: 'docs', href: `${REPO}#quick-start` },
  { id: 'issue', href: `${REPO}/issues` },
  { id: 'license', href: `${REPO}/blob/main/LICENSE` },
] as const

/** Page footer: where the code, releases and docs live. */
export function Footer() {
  const { t } = useLang()
  return (
    <Box component="footer" sx={{ borderTop: 1, borderColor: 'divider', mt: 4 }}>
      <Stack direction="row" sx={{ maxWidth: 1100, mx: 'auto', px: { xs: 2, sm: 3 }, py: 2.5, flexWrap: 'wrap', columnGap: 2.5, rowGap: 0.5 }}>
        {LINKS.map((l) => (
          <Link key={l.href} href={l.href} {...OPEN} variant="body2" color="text.secondary" underline="hover">
            {t.footer[l.id]}
          </Link>
        ))}
      </Stack>
    </Box>
  )
}
