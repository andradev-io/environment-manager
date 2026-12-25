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
import type { DotfilesPullFlow } from '../../hooks/usePhaseE'
import { RepoFacts } from './RepoFacts'

// A HEAD that names no commit: empty before the first commit, or git's
// null id (all zeros), which a machine may send instead.
function headText(head: string): string {
  return head === '' || /^0+$/.test(head) ? contentPhaseE.summary.noHead : head
}

interface PullDialogProps {
  open: boolean
  machine: string
  flow: DotfilesPullFlow
  onPull: () => void
  onShowPlan: () => void
  onClose: () => void
}

// PullDialog confirms a remote pull (no TOTP: decision 13). Before the pull
// it says what a pull changes in link mode; after it, it shows what HEAD
// moved from and to, or that the repository was up to date, and offers the
// plan, since a remote pull never links.
export function PullDialog({ open, machine, flow, onPull, onShowPlan, onClose }: PullDialogProps) {
  const t = contentPhaseE.pull
  const running = flow.loading
  const result = flow.result
  const pulled = result?.pulled
  const moved = !!pulled && typeof pulled.from === 'string' && typeof pulled.to === 'string' && pulled.from !== pulled.to

  const close = () => {
    // The pull runs on the machine whatever the dialog does: keep it open
    // until the answer is in.
    if (!running) {
      onClose()
    }
  }

  return (
    <Dialog open={open} onClose={close} maxWidth="sm" fullWidth>
      <DialogTitle>{t.title(machine)}</DialogTitle>
      <DialogContent>
        {result === null ? (
          <Box sx={{ display: 'grid', gap: 1.5 }}>
            <Typography variant="body2">{t.explain}</Typography>
            <Alert severity="warning">{t.linkedFiles}</Alert>
          </Box>
        ) : (
          <Box sx={{ display: 'grid', gap: 1.5 }}>
            <Alert severity="success">
              {moved && pulled ? t.pulled(headText(pulled.from), headText(pulled.to)) : t.upToDate}
            </Alert>
            {result.repo && <RepoFacts repo={result.repo} />}
          </Box>
        )}
        {flow.failure && <Alert severity="error" sx={{ mt: 1.5 }}>{failureText(flow.failure)}</Alert>}
      </DialogContent>
      <DialogActions>
        <Button onClick={close} variant="outlined" disabled={running}>
          {result === null ? contentPhaseE.actions.cancel : contentPhaseE.actions.close}
        </Button>
        {result === null ? (
          <Button onClick={onPull} variant="contained" disabled={running}>
            {running ? content.common.loading : t.confirm}
          </Button>
        ) : (
          <Button onClick={onShowPlan} variant="contained">
            {t.showPlan}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  )
}
