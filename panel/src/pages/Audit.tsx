import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Chip,
  MenuItem,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  TextField,
  Typography,
} from '@mui/material'
import { contentPhaseC } from '../contentPhaseC'
import { useAudit } from '../hooks/usePhaseC'
import { fetchAuditRaw } from '../api/phasec'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { statusColors } from '../theme'

const LIMITS = [50, 100, 200, 500]

export function Audit() {
  const [limit, setLimit] = useState(200)
  const { entries, loading, error, refresh } = useAudit(limit)
  const [exporting, setExporting] = useState(false)
  const [exportError, setExportError] = useState<string | null>(null)

  const handleExport = async () => {
    setExporting(true)
    setExportError(null)
    try {
      const json = await fetchAuditRaw(limit)
      // Client-side blob download of the raw audit JSON as-is.
      const blob = new Blob([json], { type: 'application/json' })
      const url = URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = 'envmgr-audit.json'
      document.body.appendChild(anchor)
      anchor.click()
      document.body.removeChild(anchor)
      URL.revokeObjectURL(url)
    } catch (err) {
      setExportError(err instanceof Error ? err.message : String(err))
    } finally {
      setExporting(false)
    }
  }

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Typography variant="h4">{contentPhaseC.audit.title}</Typography>
        <Box sx={{ flex: 1 }} />
        <TextField
          select
          size="small"
          label={contentPhaseC.audit.limitLabel}
          value={limit}
          onChange={(e) => setLimit(Number(e.target.value))}
          sx={{ width: 120 }}
        >
          {LIMITS.map((l) => (
            <MenuItem key={l} value={l}>{l}</MenuItem>
          ))}
        </TextField>
        <Button variant="outlined" onClick={() => void handleExport()} disabled={exporting}>
          {contentPhaseC.audit.exportButton}
        </Button>
      </Box>

      {exportError && (
        <Alert onClose={() => setExportError(null)} severity="error" sx={{ mb: 2 }}>
          {contentPhaseC.audit.exportError}: {exportError}
        </Alert>
      )}

      {entries.length === 0 ? (
        <EmptyState message={contentPhaseC.audit.empty} />
      ) : (
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>{contentPhaseC.audit.columnTime}</TableCell>
              <TableCell>{contentPhaseC.audit.columnWho}</TableCell>
              <TableCell>{contentPhaseC.audit.columnMachine}</TableCell>
              <TableCell>{contentPhaseC.audit.columnOp}</TableCell>
              <TableCell>{contentPhaseC.audit.columnProfile}</TableCell>
              <TableCell>{contentPhaseC.audit.columnVariable}</TableCell>
              <TableCell>{contentPhaseC.audit.columnResult}</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {entries.map((entry, index) => (
              <TableRow key={`${entry.ts}-${entry.op}-${index}`}>
                <TableCell>{new Date(entry.ts).toLocaleString()}</TableCell>
                <TableCell>{entry.who}</TableCell>
                <TableCell>{entry.machine}</TableCell>
                <TableCell sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{entry.op}</TableCell>
                <TableCell>{entry.profile ?? ''}</TableCell>
                <TableCell sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{entry.variable ?? ''}</TableCell>
                <TableCell>
                  {entry.result === 'ok' ? (
                    <Chip
                      label={contentPhaseC.audit.resultOk}
                      size="small"
                      variant="outlined"
                      sx={{ color: statusColors.online, borderColor: statusColors.online }}
                    />
                  ) : (
                    <Chip
                      label={contentPhaseC.audit.resultError}
                      size="small"
                      variant="outlined"
                      color="error"
                      title={entry.error ?? undefined}
                    />
                  )}
                  {entry.result === 'error' && entry.error && (
                    <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>
                      {entry.error}
                    </Typography>
                  )}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Box>
  )
}
