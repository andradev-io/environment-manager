import { Box, Chip, Tooltip, Typography } from '@mui/material'
import { contentConfig } from '../../contentConfig'
import type { InventoryConfig } from '../../api/types'

interface SourceBadgeProps {
  config?: InventoryConfig | null
  configInvalid?: boolean
}

// SourceBadge marks a profile that takes variables from a config server: an
// outlined config-server pill, then app/env, and a "set by parent" pill for
// a source the parent attached. A block the hub dropped shows only that it
// was invalid. Nothing for a profile without a source.
export function SourceBadge({ config, configInvalid }: SourceBadgeProps) {
  if (configInvalid) {
    return <Chip size="small" variant="outlined" color="warning" label={contentConfig.badge.invalid} />
  }
  if (!config) {
    return null
  }
  const describe = contentConfig.badge.describe(config)
  return (
    <Tooltip title={describe}>
      <Box
        component="span"
        role="img"
        aria-label={describe}
        sx={{ display: 'inline-flex', alignItems: 'center', gap: 0.75, flexWrap: 'wrap' }}
      >
        <Chip size="small" variant="outlined" color="primary" label={contentConfig.badge.label} aria-hidden />
        <Typography component="span" variant="body2" color="text.secondary" aria-hidden sx={{ fontFamily: '"JetBrains Mono", monospace' }}>
          {config.app}/{config.env}
        </Typography>
        {config.setBy === 'parent' && (
          <Chip size="small" variant="outlined" label={contentConfig.badge.setByParent} aria-hidden />
        )}
      </Box>
    </Tooltip>
  )
}
