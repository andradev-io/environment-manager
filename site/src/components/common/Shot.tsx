import Box from '@mui/material/Box'
import type { SxProps, Theme } from '@mui/material/styles'

interface Props {
  /** File name in docs/showcase/media (copied to public/media by scripts/copy-media.mjs). */
  file: string
  alt: string
  eager?: boolean
  sx?: SxProps<Theme>
}

/** A showcase GIF or screenshot in a bordered frame. Terminal recordings are dark in both themes. */
export function Shot({ file, alt, eager = false, sx }: Props) {
  return (
    <Box
      component="img"
      src={`media/${file}`}
      alt={alt}
      loading={eager ? 'eager' : 'lazy'}
      sx={[
        { display: 'block', width: '100%', height: 'auto', border: 1, borderColor: 'divider', borderRadius: '12px', bgcolor: '#1e1e2e' },
        ...(Array.isArray(sx) ? sx : sx ? [sx] : []),
      ]}
    />
  )
}
