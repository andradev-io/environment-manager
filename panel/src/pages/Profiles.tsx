import { useState } from 'react'
import { Box, Chip, Link, Table, TableBody, TableCell, TableHead, TableRow, TextField, Typography } from '@mui/material'
import { Link as RouterLink } from 'react-router-dom'
import { content } from '../content'
import { useProfiles } from '../hooks/useProfiles'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { statusColors } from '../theme'
import { contentConfig } from '../contentConfig'
import { SourceBadge } from '../components/config/SourceBadge'

export function Profiles() {
  const { profiles, loading, error, refresh } = useProfiles()
  const [search, setSearch] = useState('')

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />

  const filtered = profiles.filter((p) => p.name.toLowerCase().includes(search.toLowerCase()))

  // Group by profile name for display
  const grouped = new Map<string, typeof profiles>()
  for (const p of filtered) {
    const list = grouped.get(p.name) || []
    list.push(p)
    grouped.set(p.name, list)
  }

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Typography variant="h4">{content.profiles.title}</Typography>
      </Box>

      <TextField
        placeholder={content.profiles.searchPlaceholder}
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        size="small"
        sx={{ mb: 2, width: '100%', maxWidth: 400 }}
      />

      {grouped.size === 0 ? (
        <EmptyState message={content.profiles.empty} />
      ) : (
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>{content.profiles.columnName}</TableCell>
              <TableCell>{content.profiles.columnMachines}</TableCell>
              <TableCell>{content.profiles.columnVars}</TableCell>
              <TableCell>{contentConfig.columns.columnSource}</TableCell>
              <TableCell>{content.profiles.columnLocked}</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {Array.from(grouped.entries()).map(([name, instances]) => {
              const locked = instances.some((i) => i.locked)
              // varNames comes from a child's inventory as uploaded: null reads as none.
              const totalVars = instances.reduce((sum, i) => sum + (i.varNames ?? []).length, 0)
              const machineNames = instances.map((i) => i.machine).join(', ')

              return (
                <TableRow key={name}>
                  {/* A link, not a clickable row: the keyboard and screen
                      readers reach it, and it opens in a new tab too. */}
                  <TableCell>
                    <Link component={RouterLink} to={`/profiles/${encodeURIComponent(name)}`}>{name}</Link>
                  </TableCell>
                  <TableCell>{machineNames}</TableCell>
                  <TableCell>{totalVars}</TableCell>
                  {/* One badge per machine whose profile has a source (or
                      whose summary the hub dropped). */}
                  <TableCell>
                    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 0.5, alignItems: 'flex-start' }}>
                      {instances
                        .filter((i) => i.config || i.configInvalid)
                        .map((i) => (
                          <Box key={i.machine} sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
                            <Typography variant="caption" color="text.secondary">{i.machine}</Typography>
                            <SourceBadge config={i.config} configInvalid={i.configInvalid} />
                          </Box>
                        ))}
                    </Box>
                  </TableCell>
                  <TableCell>
                    {locked && (
                      <Chip
                        label="🔒"
                        size="small"
                        sx={{ color: statusColors.locked, borderColor: statusColors.locked }}
                        variant="outlined"
                      />
                    )}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}
    </Box>
  )
}