import {
  Alert,
  Box,
  Button,
  Chip,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { selectionOf } from '../../api/phaseF'
import type { PackageRequest, PackagesFailure } from '../../api/phaseF'
import { contentPhaseF, failureText, requesterText, selectionText, stateLabel } from '../../contentPhaseF'
import { shortId, timeText } from './requestView'

interface RequestListProps {
  requests: readonly PackageRequest[]
  loaded: boolean
  failure: PackagesFailure | null
  selectedId: string | null
  onSelect: (id: string) => void
}

// RequestList lists the hub's records of the machine's package requests,
// newest first, each with a View action that opens its details.
export function RequestList({ requests, loaded, failure, selectedId, onSelect }: RequestListProps) {
  const t = contentPhaseF.list
  return (
    <Box sx={{ display: 'grid', gap: 1 }}>
      <Typography variant="subtitle2" component="h3">{t.title}</Typography>
      {failure && <Alert severity="error">{failureText(failure)}</Alert>}
      {!loaded && !failure && <Typography variant="body2" color="text.secondary">{content.common.loading}</Typography>}
      {loaded && requests.length === 0 && <Typography variant="body2" color="text.secondary">{t.empty}</Typography>}
      {requests.length > 0 && (
        <Table size="small" aria-label={t.tableLabel}>
          <TableHead>
            <TableRow>
              <TableCell>{t.created}</TableCell>
              <TableCell>{t.askedFor}</TableCell>
              <TableCell>{t.state}</TableCell>
              <TableCell>{t.requestedBy}</TableCell>
              <TableCell />
            </TableRow>
          </TableHead>
          <TableBody>
            {requests.map((r) => (
              <TableRow key={r.id} selected={r.id === selectedId}>
                <TableCell>{timeText(r.createdAt)}</TableCell>
                <TableCell>{selectionText(selectionOf(r.spec))}</TableCell>
                <TableCell>
                  <Box sx={{ display: 'flex', gap: 0.5, flexWrap: 'wrap', alignItems: 'center' }}>
                    {stateLabel(r.state)}
                    {r.overdue === true && <Chip size="small" color="warning" label={t.overdue} />}
                    {r.unconfirmed === true && <Chip size="small" label={t.unconfirmed} />}
                  </Box>
                </TableCell>
                <TableCell>{requesterText(r.requestedBy)}</TableCell>
                <TableCell align="right">
                  <Button size="small" variant="outlined" aria-label={t.viewLabel(shortId(r.id))} onClick={() => onSelect(r.id)}>
                    {t.view}
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Box>
  )
}
