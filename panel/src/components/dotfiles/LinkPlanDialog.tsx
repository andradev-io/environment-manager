import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
  ToggleButton,
  ToggleButtonGroup,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { contentPhaseE, failureText } from '../../contentPhaseE'
import { entriesOf, isDotfilesMode, isUsablePlan } from '../../api/phaseE'
import type { DotfilesMode } from '../../api/phaseE'
import type { DotfilesPlanFlow } from '../../hooks/usePhaseE'
import { PlanTable } from './PlanTable'
import { RepoFacts } from './RepoFacts'

interface LinkPlanDialogProps {
  open: boolean
  machine: string
  // windows: the machine runs Windows, where symbolic links need Developer
  // Mode (the inventory has no flag for it), so the Copy hint is shown.
  windows: boolean
  flow: DotfilesPlanFlow
  onMode: (mode: DotfilesMode) => void
  onLink: (totpCode: string) => void
  onReload: () => void
  onClose: () => void
}

const mono = { fontFamily: '"JetBrains Mono", monospace', wordBreak: 'break-all' } as const

// LinkPlanDialog shows the machine's plan (what a link would do, and its
// plan id) and links exactly that plan after a TOTP re-check. Its only
// inputs are the mode switch and the 6-digit code: nothing typed here can
// name a path, a URL or an entry. When the machine answers that the plan
// changed, the new plan replaces the old one, the rows that differ are
// marked, and a new code is needed (the one sent was spent).
export function LinkPlanDialog({ open, machine, windows, flow, onMode, onLink, onReload, onClose }: LinkPlanDialogProps) {
  const [totpCode, setTotpCode] = useState('')
  const t = contentPhaseE.plan
  const { plan, result, loading, failure, notice } = flow
  const linking = loading === 'link'
  const usable = plan !== null && isUsablePlan(plan, flow.mode)
  const change = usable && typeof plan.counts.change === 'number' ? plan.counts.change : 0
  const canLink = usable && change > 0 && result === null
  const planEntries = entriesOf(plan)
  const resultEntries = entriesOf(result)
  const symlinkRefused = [...planEntries, ...resultEntries].some((e) => e.reason === 'symlink_not_permitted')
  const failed = result !== null && typeof result.counts?.failed === 'number' ? result.counts.failed : 0
  const linkedText = (): string => {
    const changed = result?.counts?.changed ?? 0
    const ok = result?.counts?.ok ?? 0
    const skipped = result?.counts?.skipped ?? 0
    if (failed === 0) {
      return t.linked(changed, ok, skipped)
    }
    // Never claim the others were done when there were none.
    return changed + ok + skipped === 0 ? t.linkedNothing(failed) : t.linkedWithFailures(changed, ok, skipped, failed)
  }
  // A changed plan asks for a new code only when it has something to link.
  const changedText = (flow.changed.size > 0 ? t.changed : t.changedUnlisted) + (canLink ? ` ${t.newCode}` : '')

  const submit = () => {
    // A code is good for one attempt: the hub claims its time step before
    // any work, so the field is cleared whatever the answer.
    const code = totpCode
    setTotpCode('')
    onLink(code)
  }

  const changeMode = (_: unknown, next: unknown) => {
    if (isDotfilesMode(next) && next !== flow.mode) {
      setTotpCode('')
      onMode(next)
    }
  }

  const close = () => {
    // A link runs on the machine whatever the dialog does: keep it open
    // until the answer is in.
    if (linking) {
      return
    }
    setTotpCode('')
    onClose()
  }

  return (
    <Dialog open={open} onClose={close} maxWidth="lg" fullWidth>
      <DialogTitle>{t.title(machine)}</DialogTitle>
      <DialogContent>
        <Box sx={{ display: 'grid', gap: 2 }}>
          <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, flexWrap: 'wrap' }}>
            <Typography variant="body2" color="text.secondary" id="dotfiles-mode-label">{t.modeLabel}</Typography>
            <ToggleButtonGroup
              exclusive
              size="small"
              value={flow.mode}
              onChange={changeMode}
              aria-labelledby="dotfiles-mode-label"
              disabled={loading !== null}
            >
              <ToggleButton value="link">{t.modeLink}</ToggleButton>
              <ToggleButton value="copy">{t.modeCopy}</ToggleButton>
            </ToggleButtonGroup>
          </Box>

          {(windows || symlinkRefused) && flow.mode === 'link' && <Alert severity="info">{t.copyHint}</Alert>}

          {notice === 'changed' && <Alert severity="warning">{changedText}</Alert>}
          {notice === 'stale' && (
            <Alert
              severity="warning"
              action={<Button size="small" onClick={onReload} disabled={loading !== null}>{t.reload}</Button>}
            >
              {t.stale}
            </Alert>
          )}
          {failure && <Alert severity="error">{failureText(failure)}</Alert>}
          {flow.partial.length > 0 && (
            <Box sx={{ display: 'grid', gap: 1 }}>
              <Typography variant="body2">{contentPhaseE.stoppedDone}</Typography>
              <PlanTable entries={flow.partial} kind="link" />
            </Box>
          )}
          {loading === 'plan' && <Typography variant="body2">{content.common.loading}</Typography>}

          {result !== null ? (
            <Box sx={{ display: 'grid', gap: 1 }}>
              <Alert severity={failed > 0 ? 'warning' : 'success'}>{linkedText()}</Alert>
              <PlanTable entries={resultEntries} kind="link" />
            </Box>
          ) : (
            usable && (
              <Box sx={{ display: 'grid', gap: 1 }}>
                {plan.repo && plan.repo.git !== false && <RepoFacts repo={plan.repo} />}
                <Box>
                  <Typography variant="caption" color="text.secondary">{t.planId}</Typography>
                  <Typography variant="body2" sx={mono} data-testid="dotfiles-plan-id">{plan.planId}</Typography>
                </Box>
                <Typography variant="body2">
                  {t.counts(change, plan.counts.ok ?? 0, plan.counts.skipped ?? 0, plan.counts.refused ?? 0)}
                </Typography>
                <PlanTable entries={planEntries} kind="plan" changed={flow.changed} />
                {change === 0 && <Alert severity="success">{t.inPlace}</Alert>}
              </Box>
            )
          )}

          {canLink && (
            <TextField
              margin="dense"
              label={content.reveal.totpLabel}
              type="text"
              value={totpCode}
              onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
              disabled={loading !== null}
              helperText={t.totpHelper}
              slotProps={{ htmlInput: { inputMode: 'numeric', autoComplete: 'one-time-code' } }}
              sx={{ maxWidth: 220 }}
            />
          )}
        </Box>
      </DialogContent>
      <DialogActions>
        <Button onClick={close} variant="outlined" disabled={linking}>
          {contentPhaseE.actions.close}
        </Button>
        {canLink && (
          <Button onClick={submit} variant="contained" disabled={loading !== null || totpCode.length !== 6}>
            {linking ? content.common.loading : t.link}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  )
}
