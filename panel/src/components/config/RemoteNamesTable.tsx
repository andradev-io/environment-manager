import { Box, Table, TableBody, TableCell, TableHead, TableRow, Typography } from '@mui/material'
import { contentConfig } from '../../contentConfig'
import type { InventoryConfig } from '../../api/types'

const mono = { fontFamily: '"JetBrains Mono", monospace' }

interface RemoteNamesTableProps {
  profile: string
  machine: string
  config: InventoryConfig
  // The profile's local variable names on that machine: a remote name also
  // set locally is overridden there.
  varNames: readonly string[]
}

// RemoteNamesTable lists the variable names the machine's last fetch of the
// source brought (from its cache): names only. A value stays on the machine,
// so a row has no value, no Reveal and no Set.
export function RemoteNamesTable({ profile, machine, config, varNames }: RemoteNamesTableProps) {
  const t = contentConfig.variables
  if (config.setBy === 'parent' && config.keyState === 'missing') {
    return <Typography variant="body2" color="text.secondary">{t.parentMissing}</Typography>
  }
  if (config.noCache) {
    return <Typography variant="body2" color="text.secondary">{t.noCache(profile)}</Typography>
  }
  // A Go nil slice arrives as null; the hub checked the names.
  const names = config.remoteNames ?? []
  const local = new Set(varNames)
  return (
    <Box>
      {names.length > 0 && (
        <Table size="small" aria-label={t.tableLabel(machine)}>
          <TableHead>
            <TableRow>
              <TableCell>{t.columnName}</TableCell>
              <TableCell>{t.columnValue}</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {names.map((name) => (
              <TableRow key={name}>
                <TableCell sx={mono}>{name}</TableCell>
                <TableCell sx={{ color: 'text.secondary' }}>
                  {local.has(name) ? `${t.remoteValue}; ${t.overridden}` : t.remoteValue}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mt: 0.5 }}>
        {t.count(config.remoteCount)}
        {config.remoteNamesCut ? ` (${t.cut})` : ''}
      </Typography>
    </Box>
  )
}
