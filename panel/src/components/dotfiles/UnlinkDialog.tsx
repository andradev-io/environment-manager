import {
  Alert,
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { contentPhaseE, failureText } from '../../contentPhaseE'
import { entriesOf } from '../../api/phaseE'
import type { DotfilesEntry } from '../../api/phaseE'
import type { DotfilesUnlinkFlow } from '../../hooks/usePhaseE'
import { PlanTable } from './PlanTable'

interface UnlinkDialogProps {
  open: boolean
  machine: string
  flow: DotfilesUnlinkFlow
  onConfirm: () => void
  // onReload runs the dry run again after a real unlink that may have run in
  // part dropped it.
  onReload: () => void
  onClose: () => void
}

// The ops of a dry-run unlink that a real unlink would act on: a link or
// copy removed (with or without its backup put back), a record entry dropped.
const WOULD_CHANGE: ReadonlySet<string> = new Set(['unlinked', 'unlinked+would-restore', 'gone', 'gone+would-restore'])

function keepsCopies(entries: readonly DotfilesEntry[]): boolean {
  return entries.some((e) => e.reason === 'copy_kept')
}

// UnlinkDialog shows what an unlink would remove and restore (the dry run
// runs when the dialog opens), then unlinks after a confirm: no TOTP
// (decision 12). A remote unlink never forces and always restores, so
// copies come back kept; the dialog says how to remove them on the machine.
// A real unlink that may have run in part (a timeout, no answer) drops the
// dry run: another unlink needs a fresh one.
export function UnlinkDialog({ open, machine, flow, onConfirm, onReload, onClose }: UnlinkDialogProps) {
  const t = contentPhaseE.unlink
  const { preview, result, loading, failure, notice } = flow
  const running = loading !== null
  const previewEntries = entriesOf(preview)
  const resultEntries = entriesOf(result)
  // Only a preview that says it is a dry run (dryRun exactly true) leads to
  // a real unlink: a broken answer, or one without the flag, never does.
  const wouldChange = preview !== null && preview.dryRun === true &&
    previewEntries.some((e) => typeof e.op === 'string' && WOULD_CHANGE.has(e.op))
  const copies = keepsCopies(result !== null ? resultEntries : previewEntries)
  const failed = result !== null && typeof result.counts?.failed === 'number' ? result.counts.failed : 0

  const close = () => {
    // A real unlink runs on the machine whatever the dialog does: keep it
    // open until the answer is in.
    if (loading !== 'unlink') {
      onClose()
    }
  }

  return (
    <Dialog open={open} onClose={close} maxWidth="lg" fullWidth>
      <DialogTitle>{t.title(machine)}</DialogTitle>
      <DialogContent>
        <Box sx={{ display: 'grid', gap: 1.5 }}>
          {loading === 'preview' && <Typography variant="body2">{content.common.loading}</Typography>}
          {notice === 'stale' && (
            <Alert
              severity="warning"
              action={<Button size="small" onClick={onReload} disabled={running}>{t.reload}</Button>}
            >
              {t.stale}
            </Alert>
          )}
          {failure && <Alert severity="error">{failureText(failure)}</Alert>}
          {flow.partial.length > 0 && (
            <Box sx={{ display: 'grid', gap: 1 }}>
              <Typography variant="body2">{contentPhaseE.stoppedDone}</Typography>
              <PlanTable entries={flow.partial} kind="unlink" />
            </Box>
          )}

          {preview !== null && result === null && (
            <>
              {preview.dryRun === true && <Alert severity="info">{t.preview}</Alert>}
              <Typography variant="body2">{t.recorded(typeof preview.recorded === 'number' ? preview.recorded : 0)}</Typography>
              {previewEntries.length > 0 && <PlanTable entries={previewEntries} kind="unlinkDryRun" />}
              {preview.dryRun !== true
                ? <Alert severity="error">{contentPhaseE.codes.invalid_answer}</Alert>
                : !wouldChange && <Alert severity="success">{t.nothing}</Alert>}
            </>
          )}

          {result !== null && (
            <>
              <Alert severity={failed > 0 ? 'warning' : 'success'}>
                {failed > 0
                  ? t.doneWithFailures(failed)
                  : t.done(result.counts?.unlinked ?? 0, result.counts?.restored ?? 0, result.counts?.kept ?? 0, result.counts?.gone ?? 0)}
              </Alert>
              {resultEntries.length > 0 && <PlanTable entries={resultEntries} kind="unlink" />}
            </>
          )}

          {copies && <Alert severity="info">{t.copiesKept}</Alert>}
        </Box>
      </DialogContent>
      <DialogActions>
        <Button onClick={close} variant="outlined" disabled={loading === 'unlink'}>
          {result === null ? contentPhaseE.actions.cancel : contentPhaseE.actions.close}
        </Button>
        {result === null && preview !== null && wouldChange && (
          <Button onClick={onConfirm} variant="contained" color="error" disabled={running}>
            {loading === 'unlink' ? content.common.loading : t.confirm}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  )
}
