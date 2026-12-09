import { Box, Chip, Table, TableBody, TableCell, TableHead, TableRow, Typography } from '@mui/material'
import { dotfilesEntryKeys } from '../../api/phaseE'
import type { DotfilesEntry } from '../../api/phaseE'
import { contentPhaseE, opText, reasonText, stateText } from '../../contentPhaseE'

// The kinds of entry table: a status, a plan (a dry-run link), a link's
// result, an unlink's dry run and a real unlink's result.
export type EntryTableKind = 'status' | 'plan' | 'link' | 'unlinkDryRun' | 'unlink'

interface PlanTableProps {
  entries: readonly DotfilesEntry[]
  kind: EntryTableKind
  // Keys (dotfilesEntryKeys) of the rows that differ from the plan seen
  // before: marked Changed.
  changed?: ReadonlySet<string>
}

const mono = { fontFamily: '"JetBrains Mono", monospace', wordBreak: 'break-all' } as const

// text reads one entry field as text: the hub validates answers, but a field
// of another type is shown as nothing rather than handed to React.
function text(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

function count(v: unknown): number {
  return typeof v === 'number' && Number.isFinite(v) ? v : 0
}

// Destination: the resolved "~/..." target, or the base name outside the
// home folder; the manifest's own text below it when it reads differently.
function Destination({ entry }: { entry: DotfilesEntry }) {
  const shown = text(entry.target) || text(entry.name) || text(entry.dest)
  const dest = text(entry.dest)
  return (
    <Box>
      <Typography variant="body2" sx={mono}>{shown || contentPhaseE.table.none}</Typography>
      {dest !== '' && dest !== shown && (
        <Typography variant="caption" color="text.secondary" sx={mono}>{dest}</Typography>
      )}
    </Box>
  )
}

function opContext(kind: EntryTableKind): 'plan' | 'link' | 'unlinkDryRun' | 'unlink' {
  return kind === 'status' ? 'plan' : kind
}

// PlanTable lists dotfiles entries. Every cell is built from the entry's
// codes (state, op, reason) through contentPhaseE, plus the names the hub
// validated (repository-relative source, "~"-relative target, base names,
// the manifest's destination text); never text the machine wrote.
export function PlanTable({ entries, kind, changed }: PlanTableProps) {
  const keys = dotfilesEntryKeys(entries)
  const showState = kind === 'status' || kind === 'plan'
  const showOp = kind !== 'status'
  const showBackup = kind !== 'status'
  const showReason = kind !== 'status'
  const showNewer = kind === 'unlinkDryRun' || kind === 'unlink'
  const opHeader = kind === 'plan' || kind === 'unlinkDryRun' ? contentPhaseE.table.willHappen : contentPhaseE.table.result
  const backupHeader = kind === 'plan' ? contentPhaseE.table.movesAside : contentPhaseE.table.backup

  return (
    <Table size="small">
      <TableHead>
        <TableRow>
          <TableCell>{contentPhaseE.table.destination}</TableCell>
          <TableCell>{contentPhaseE.table.source}</TableCell>
          {showState && <TableCell>{contentPhaseE.table.state}</TableCell>}
          {showOp && <TableCell>{opHeader}</TableCell>}
          {showBackup && <TableCell>{backupHeader}</TableCell>}
          {showReason && <TableCell>{contentPhaseE.table.reason}</TableCell>}
          {showNewer && <TableCell>{contentPhaseE.table.newerBackups}</TableCell>}
        </TableRow>
      </TableHead>
      <TableBody>
        {entries.map((entry, i) => {
          const key = keys[i]
          const isChanged = changed?.has(key) === true
          const failed = entry.failed === true
          const op = text(entry.op)
          const backup = text(entry.backup)
          const reason = text(entry.reason)
          const newer = count(entry.newerBackups)
          return (
            <TableRow
              key={key}
              data-changed={isChanged ? 'true' : undefined}
              data-failed={failed ? 'true' : undefined}
              sx={isChanged ? { bgcolor: 'rgba(255, 152, 0, 0.12)' } : undefined}
            >
              <TableCell>
                <Destination entry={entry} />
                {isChanged && <Chip label={contentPhaseE.table.changedMark} size="small" color="warning" sx={{ mt: 0.5 }} />}
              </TableCell>
              <TableCell sx={mono}>{text(entry.src) || contentPhaseE.table.none}</TableCell>
              {showState && <TableCell>{text(entry.state) ? stateText(text(entry.state)) : contentPhaseE.table.none}</TableCell>}
              {showOp && (
                <TableCell>
                  {op ? opText(op, opContext(kind)) : contentPhaseE.table.none}
                  {failed && <Chip label={contentPhaseE.table.failedMark} size="small" color="error" sx={{ ml: 1 }} />}
                </TableCell>
              )}
              {showBackup && (
                <TableCell sx={mono}>
                  {backup ? (kind === 'plan' ? `✓ ${backup}` : backup) : ''}
                </TableCell>
              )}
              {showReason && <TableCell>{reason ? reasonText(reason) : ''}</TableCell>}
              {showNewer && <TableCell>{newer > 0 ? newer : ''}</TableCell>}
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
