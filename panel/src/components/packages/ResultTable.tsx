import { Box, Chip, Table, TableBody, TableCell, TableHead, TableRow, Typography } from '@mui/material'
import type { PackagesResult, PackagesResultItem } from '../../api/phaseF'
import { contentPhaseF, needsPersonText, outcomeText } from '../../contentPhaseF'

const mono = { fontFamily: '"JetBrains Mono", monospace', wordBreak: 'break-all' } as const

function text(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

interface ResultTableProps {
  result: PackagesResult
  items: readonly PackagesResultItem[]
}

// ResultTable shows what an approved run did: its exit code, whether a
// restart or a new shell is needed, and per package its outcome.
export function ResultTable({ result, items }: ResultTableProps) {
  const t = contentPhaseF.result
  const exitCode = typeof result.exitCode === 'number' && Number.isFinite(result.exitCode) ? result.exitCode : null
  return (
    <Box sx={{ display: 'grid', gap: 1 }}>
      {exitCode !== null && <Typography variant="body2">{t.exitCode(exitCode)}</Typography>}
      {result.reboot === true && <Typography variant="body2">{t.reboot}</Typography>}
      {result.newShell === true && <Typography variant="body2">{t.newShell}</Typography>}
      <Table size="small" aria-label={t.tableLabel}>
        <TableHead>
          <TableRow>
            <TableCell>{t.package}</TableCell>
            <TableCell>{t.outcome}</TableCell>
            <TableCell>{t.manager}</TableCell>
            <TableCell>{t.elevated}</TableCell>
          </TableRow>
        </TableHead>
        <TableBody>
          {items.map((item, i) => {
            const manager = text(item.manager)
            return (
              <TableRow key={`${text(item.name)}#${i}`}>
                <TableCell sx={mono}>{text(item.name)}</TableCell>
                <TableCell>
                  {outcomeText(text(item.outcome))}
                  {item.outcome === 'needs_person' && (
                    <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>
                      {needsPersonText(manager)}
                    </Typography>
                  )}
                </TableCell>
                <TableCell>{manager || contentPhaseF.plan.noManager}</TableCell>
                <TableCell>
                  {item.elevated === true && <Chip size="small" color="warning" label={contentPhaseF.plan.sudo} />}
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </Box>
  )
}
