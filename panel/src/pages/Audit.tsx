import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Chip,
  LinearProgress,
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
import { contentConfig } from '../contentConfig'
import { useAudit } from '../hooks/usePhaseC'
import { exportAuditJsonl } from '../api/phasec'
import type { AuditEntry } from '../api/phasec'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { statusColors } from '../theme'

const LIMITS = [50, 100, 200, 500]

// downloadText saves text as a file through a temporary object URL.
function downloadText(text: string, fileName: string, type: string) {
  const blob = new Blob([text], { type })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = fileName
  document.body.appendChild(anchor)
  anchor.click()
  document.body.removeChild(anchor)
  URL.revokeObjectURL(url)
}

// ATTACH_OP is the audit op of a config-server source attach (phase G): its
// target holds the server, beside app and env.
const ATTACH_OP = 'profiles.source-attach'

// AuditDetails shows what an entry acted on besides its machine, profile and
// variable, one labelled line each: the target (a grant, token, template,
// webhook subscription or delivery, a saved config server, or a hosts
// entry's hostnames), that server's URL, an invite's access and grants, the
// hosts group and the tags; for a config-server source attach, "app/env on
// <server>". The hub writes names there, never a value.
function AuditDetails({ entry }: { entry: AuditEntry }) {
  const lines: [string, string][] = []
  if (entry.op === ATTACH_OP && entry.app && entry.env) {
    lines.push([contentConfig.audit.detailSource, contentConfig.audit.source(entry.app, entry.env, entry.target ?? '')])
  } else if (entry.target) {
    lines.push([contentPhaseC.audit.detailTarget, entry.target])
  }
  if (entry.server) {
    lines.push([contentPhaseC.audit.detailServer, entry.server])
  }
  if (entry.role) {
    lines.push([contentPhaseC.audit.detailRole, entry.role])
  }
  if (entry.grants && entry.grants.length > 0) {
    lines.push([contentPhaseC.audit.detailGrants, entry.grants.join(', ')])
  }
  if (entry.group) {
    lines.push([contentPhaseC.audit.detailGroup, entry.group])
  }
  if (entry.tags && entry.tags.length > 0) {
    lines.push([contentPhaseC.audit.detailTags, entry.tags.join(', ')])
  }
  return lines.map(([label, text]) => (
    <Typography key={label} variant="body2" sx={{ display: 'block', wordBreak: 'break-all' }}>
      <Box component="span" sx={{ color: 'text.secondary' }}>{label}: </Box>
      <Box component="span" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{text}</Box>
    </Typography>
  ))
}

export function Audit() {
  const [limit, setLimit] = useState(200)
  // cursors is the trail of `before` cursors that led to the shown page; an
  // empty trail is the newest page. Going back pops one.
  const [cursors, setCursors] = useState<string[]>([])
  const before = cursors.length > 0 ? cursors[cursors.length - 1] : undefined
  const { entries, next, loading, fetching, error, refresh } = useAudit(limit, before)
  const [exporting, setExporting] = useState(false)
  const [exportError, setExportError] = useState<string | null>(null)
  // shownPage numbers the page whose rows are on screen. While another page
  // loads, the previous page's rows stay (under a busy table), so the label
  // follows the requested page only once its answer has arrived: page 1's
  // entries are never labelled as page 2.
  const requestedPage = cursors.length + 1
  const [shownPage, setShownPage] = useState(requestedPage)
  if (!fetching && shownPage !== requestedPage) {
    setShownPage(requestedPage)
  }

  const changeLimit = (value: number) => {
    setLimit(value)
    setCursors([])
  }

  const showOlder = () => {
    if (next) {
      setCursors((trail) => [...trail, next])
    }
  }

  const handleExport = async () => {
    setExporting(true)
    setExportError(null)
    try {
      // Every page of the log (rotated files included), oldest first, one
      // entry per line.
      const jsonl = await exportAuditJsonl()
      downloadText(jsonl, 'envmgr-audit.jsonl', 'application/x-ndjson')
    } catch (err) {
      setExportError(err instanceof Error ? err.message : String(err))
    } finally {
      setExporting(false)
    }
  }

  if (loading) return <LoadingState />

  const firstPage = cursors.length === 0

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 1 }}>
        <Typography variant="h4">{contentPhaseC.audit.title}</Typography>
        <Box sx={{ flex: 1 }} />
        <TextField
          select
          size="small"
          label={contentPhaseC.audit.limitLabel}
          value={limit}
          onChange={(e) => changeLimit(Number(e.target.value))}
          sx={{ width: 120 }}
        >
          {LIMITS.map((l) => (
            <MenuItem key={l} value={l}>{l}</MenuItem>
          ))}
        </TextField>
        <Button variant="outlined" onClick={() => void handleExport()} disabled={exporting}>
          {exporting ? contentPhaseC.audit.exportingButton : contentPhaseC.audit.exportButton}
        </Button>
      </Box>
      <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mb: 1 }}>
        {contentPhaseC.audit.exportHint}
      </Typography>

      {exportError && (
        <Alert onClose={() => setExportError(null)} severity="error" sx={{ mt: 1, mb: 1 }}>
          {contentPhaseC.audit.exportError}: {exportError}
        </Alert>
      )}

      {/* A page on its way shows a bar here; the box keeps its height, so
          the rows below do not jump when it comes and goes. */}
      <Box sx={{ height: 4, mb: 1 }}>
        {fetching && <LinearProgress aria-label={contentPhaseC.audit.pageLoading} />}
      </Box>

      {/* A failed page keeps the paging controls below, so a bad page can
          be left for the newest one instead of only retried. */}
      {error ? (
        <ErrorState message={error} onRetry={refresh} />
      ) : entries.length === 0 ? (
        <EmptyState message={shownPage === 1 ? contentPhaseC.audit.empty : contentPhaseC.audit.emptyPage} />
      ) : (
        <Table size="small" aria-busy={fetching}>
          <TableHead>
            <TableRow>
              <TableCell>{contentPhaseC.audit.columnTime}</TableCell>
              <TableCell>{contentPhaseC.audit.columnWho}</TableCell>
              <TableCell>{contentPhaseC.audit.columnMachine}</TableCell>
              <TableCell>{contentPhaseC.audit.columnOp}</TableCell>
              <TableCell>{contentPhaseC.audit.columnProfile}</TableCell>
              <TableCell>{contentPhaseC.audit.columnVariable}</TableCell>
              <TableCell>{contentPhaseC.audit.columnDetails}</TableCell>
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
                  <AuditDetails entry={entry} />
                </TableCell>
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

      <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, mt: 2 }}>
        <Button size="small" onClick={() => setCursors([])} disabled={fetching || firstPage}>
          {contentPhaseC.audit.newestButton}
        </Button>
        <Button size="small" onClick={() => setCursors((trail) => trail.slice(0, -1))} disabled={fetching || firstPage}>
          {contentPhaseC.audit.newerButton}
        </Button>
        <Typography variant="body2" color="text.secondary">
          {contentPhaseC.audit.pageLabel(shownPage)}
        </Typography>
        <Button size="small" onClick={showOlder} disabled={fetching || !next || error !== null}>
          {contentPhaseC.audit.olderButton}
        </Button>
      </Box>
    </Box>
  )
}
