import { Chip, Table, TableBody, TableCell, TableHead, TableRow, Typography } from '@mui/material'
import type { PackagesPlanItem } from '../../api/phaseF'
import { contentPhaseF, needsPersonText, planStatusText } from '../../contentPhaseF'

const mono = { fontFamily: '"JetBrains Mono", monospace', wordBreak: 'break-all' } as const

// text reads one item field as text: the hub validates reports, but a field
// of another type is shown as nothing rather than handed to React.
function text(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

// PlanSummaryTable shows the plan summary the machine reported: per package
// its status, manager and package id, and a sudo badge for a step that runs
// as root through sudo (only Unix plans have one). Never a command line: the
// full commands are shown only on the machine.
export function PlanSummaryTable({ items }: { items: readonly PackagesPlanItem[] }) {
  const t = contentPhaseF.plan
  return (
    <Table size="small" aria-label={t.tableLabel}>
      <TableHead>
        <TableRow>
          <TableCell>{t.package}</TableCell>
          <TableCell>{t.status}</TableCell>
          <TableCell>{t.manager}</TableCell>
          <TableCell>{t.packageId}</TableCell>
          <TableCell>{t.elevated}</TableCell>
        </TableRow>
      </TableHead>
      <TableBody>
        {items.map((item, i) => {
          const manager = text(item.manager)
          const bucket = text(item.bucket)
          return (
            <TableRow key={`${text(item.name)}#${i}`}>
              <TableCell sx={mono}>{text(item.name)}</TableCell>
              <TableCell>
                {planStatusText(text(item.status))}
                {item.status === 'needs_person' && (
                  <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>
                    {needsPersonText(manager)}
                  </Typography>
                )}
              </TableCell>
              <TableCell>{manager || t.noManager}</TableCell>
              <TableCell sx={mono}>
                {text(item.id)}
                {bucket && (
                  <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>{t.bucket(bucket)}</Typography>
                )}
              </TableCell>
              <TableCell>
                {(item.sudo === true || item.elevated === true) && <Chip size="small" color="warning" label={t.sudo} />}
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
