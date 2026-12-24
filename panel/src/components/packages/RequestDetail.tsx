import { Fragment, useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Paper,
  Step,
  StepLabel,
  Stepper,
  TextField,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { isFinalState, isOpenRequest, planItemsOf, resultItemsOf, selectionOf } from '../../api/phaseF'
import type { PackageRequest, PackagesPlanSteps } from '../../api/phaseF'
import { isTotpCode } from '../../api/phaseE'
import { contentPhaseF, failureText, requestMessage, requesterText, selectionText } from '../../contentPhaseF'
import {
  usePackagesCancel,
  usePackagesPolling,
  usePackagesRequest,
  usePackagesSend,
} from '../../hooks/usePhaseF'
import type { PackagesActionOutcome } from '../../hooks/usePhaseF'
import { PlanSummaryTable } from './PlanSummaryTable'
import { ResultTable } from './ResultTable'
import { neverSent, requestStepper, shortId, timeText } from './requestView'
import { canCancel } from './tabView'

interface RequestDetailProps {
  machine: string
  requestId: string
  // The list's copy, shown until the request's own answer arrives.
  listed: PackageRequest | null
  online: boolean
  // The tab allows sending a held request (no banner blocks it).
  canSend: boolean
  // onOutcome hears every send and cancel outcome (banners, reloads).
  onOutcome: (outcome: PackagesActionOutcome | null) => void
  onClose: () => void
}

const CANCELLABLE: readonly string[] = ['held', 'requested', 'planning', 'awaiting_approval']

function count(v: unknown): number | null {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : null
}

// stepsText sums up a plan's steps: installs, and whether sudo asks or the
// package lists are refreshed first.
function stepsText(steps: PackagesPlanSteps | null | undefined): string | null {
  const install = count(steps?.install)
  if (steps === null || steps === undefined || install === null) {
    return null
  }
  const p = contentPhaseF.plan
  return [p.steps(install), steps.sudoValidate === true ? p.sudoValidate : '', steps.refresh === true ? p.refresh : '']
    .filter(Boolean)
    .join('; ')
}

function Facts({ request }: { request: PackageRequest }) {
  const d = contentPhaseF.detail
  // A draft that never left the hub was drafted, not requested.
  const rows: [string, string][] = [[d.askedFor, selectionText(selectionOf(request.spec))]]
  if (!neverSent(request)) {
    rows.push([d.requestedBy, requesterText(request.requestedBy)])
  }
  if (request.draftedBy) {
    rows.push([d.draftedBy, requesterText(request.draftedBy)])
  }
  rows.push([d.created, timeText(request.createdAt)])
  if (request.lastHeardAt) {
    rows.push([d.lastHeard, timeText(request.lastHeardAt)])
  }
  if (request.approved === true) {
    rows.push([d.approved, d.yes])
  }
  return (
    <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', columnGap: 2, rowGap: 0.5 }}>
      {rows.map(([label, value]) => (
        <Fragment key={label}>
          <Typography variant="body2" color="text.secondary">{label}</Typography>
          <Typography variant="body2">{value}</Typography>
        </Fragment>
      ))}
    </Box>
  )
}

function Progress({ request }: { request: PackageRequest }) {
  const view = requestStepper(request)
  return (
    <Box role="group" aria-label={contentPhaseF.stepper.label}>
      <Stepper activeStep={view.active} alternativeLabel>
        {view.steps.map((step, i) => (
          <Step key={i} completed={step.completed}>
            <StepLabel error={step.error} aria-current={i === view.active ? 'step' : undefined}>{step.label}</StepLabel>
          </Step>
        ))}
      </Stepper>
    </Box>
  )
}

function PlanSection({ request }: { request: PackageRequest }) {
  const p = contentPhaseF.plan
  const plan = request.plan ?? null
  const steps = plan ? stepsText(plan.steps) : null
  return (
    <Box sx={{ display: 'grid', gap: 1 }}>
      <Typography variant="subtitle2" component="h4">{p.title}</Typography>
      <Typography variant="body2">{p.fullCommands}</Typography>
      {plan === null ? (
        <Typography variant="body2" color="text.secondary">{isFinalState(request.state) ? p.noneFinal : p.none}</Typography>
      ) : (
        <>
          {steps && <Typography variant="body2" color="text.secondary">{steps}</Typography>}
          <PlanSummaryTable items={planItemsOf(request)} />
        </>
      )}
    </Box>
  )
}

// RequestDetail shows one request: its progress, its fixed message, the plan
// summary and the result the machine reported, and the actions it allows
// (Send for a held request, after a TOTP re-check; Cancel until it runs).
// Mount it once per request id.
export function RequestDetail({ machine, requestId, listed, online, canSend, onOutcome, onClose }: RequestDetailProps) {
  const detail = usePackagesRequest(machine, requestId)
  const send = usePackagesSend(machine)
  const cancel = usePackagesCancel(machine)
  const [totpCode, setTotpCode] = useState('')
  const shown = detail.request ?? listed
  usePackagesPolling(detail.poll, shown !== null && isOpenRequest(shown))

  const settle = (outcome: PackagesActionOutcome | null) => {
    onOutcome(outcome)
    if (outcome === null) {
      return
    }
    if (outcome.ok && outcome.request) {
      detail.show(outcome.request)
    }
    void detail.refresh()
  }

  const d = contentPhaseF.detail
  const running = send.running || cancel.running

  const header = (
    <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 1 }}>
      <Typography variant="subtitle2" component="h3">{d.title(shortId(requestId))}</Typography>
      <Button size="small" onClick={onClose}>{d.close}</Button>
    </Box>
  )

  if (shown === null) {
    return (
      <Paper variant="outlined" sx={{ p: 2, display: 'grid', gap: 1.5 }}>
        {header}
        {detail.failure
          ? <Alert severity="error">{failureText(detail.failure)}</Alert>
          : <Typography variant="body2" color="text.secondary">{d.loading}</Typography>}
      </Paper>
    )
  }

  // A code is good for one attempt: the hub claims its time step before any
  // work, so the field is cleared at once.
  const onSend = () => {
    const code = totpCode
    setTotpCode('')
    void send.send(shown, code).then(settle)
  }

  const held = shown.state === 'held'
  const result = shown.result ?? null

  return (
    <Paper variant="outlined" sx={{ p: 2, display: 'grid', gap: 1.5 }}>
      {header}
      <Progress request={shown} />
      <Typography variant="body2">{requestMessage(shown.state, shown.reason)}</Typography>
      {shown.overdue === true && <Alert severity="warning">{d.overdue(timeText(shown.lastHeardAt || shown.createdAt))}</Alert>}
      {shown.unconfirmed === true && <Alert severity="info">{d.unconfirmed}</Alert>}
      {detail.failure && <Alert severity="error">{failureText(detail.failure)}</Alert>}
      <Facts request={shown} />
      <PlanSection request={shown} />
      {result && (
        <Box sx={{ display: 'grid', gap: 1 }}>
          <Typography variant="subtitle2" component="h4">{contentPhaseF.result.title}</Typography>
          <ResultTable result={result} items={resultItemsOf(shown)} />
        </Box>
      )}

      {held && (
        <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'flex-start' }}>
          <TextField
            size="small"
            label={content.reveal.totpLabel}
            value={totpCode}
            onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
            disabled={!canSend || running}
            helperText={d.sendHelper}
            slotProps={{ htmlInput: { inputMode: 'numeric', autoComplete: 'one-time-code' } }}
            sx={{ maxWidth: 320 }}
          />
          <Button variant="contained" disabled={!canSend || running || !isTotpCode(totpCode)} onClick={onSend}>
            {d.send}
          </Button>
        </Box>
      )}
      {CANCELLABLE.includes(shown.state) && (
        <Box>
          <Button
            variant="outlined"
            color="error"
            disabled={!canCancel(shown.state, online) || running}
            onClick={() => void cancel.cancel(shown).then(settle)}
          >
            {d.cancel}
          </Button>
        </Box>
      )}
      {shown.state === 'running' && <Typography variant="body2" color="text.secondary">{d.cancelRunning}</Typography>}
      {send.failure && <Alert severity="error">{failureText(send.failure)}</Alert>}
      {cancel.failure && <Alert severity="error">{failureText(cancel.failure, 'cancel')}</Alert>}
    </Paper>
  )
}
