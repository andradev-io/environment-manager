import { isFinalState } from '../../api/phaseF'
import type { PackageRequest } from '../../api/phaseF'
import { contentPhaseF, stateLabel } from '../../contentPhaseF'

// How the Packages tab shows one request: its stepper, short id and times.

export interface StepView {
  label: string
  completed: boolean
  error: boolean
}

export interface StepperView {
  // The step the request is at now (the last one once it has ended).
  active: number
  steps: StepView[]
}

const STAGE: Readonly<Record<string, number>> = {
  held: 0,
  requested: 0,
  planning: 1,
  awaiting_approval: 2,
  running: 3,
}

const FINAL_STEP = 4

// requestStepper lays a request on its five steps: requested (or held),
// planning, waiting for approval at the machine, running, and the end. A
// request that has ended shows the steps it is known to have passed: a plan
// means it was planned and shown for approval, approved means it ran.
export function requestStepper(r: Pick<PackageRequest, 'state' | 'approved' | 'plan'>): StepperView {
  const s = contentPhaseF.stepper
  const final = isFinalState(r.state)
  const active = final ? FINAL_STEP : (STAGE[r.state] ?? 0)
  const planned = r.plan !== null && r.plan !== undefined
  const ran = r.approved === true
  const passed = (step: number) => (final ? step === 0 || (step < 3 && planned) || (step === 3 && ran) : step < active)
  const labels = [
    r.state === 'held' ? s.held : s.requested,
    s.planning,
    s.awaitingApproval,
    s.running,
    final ? stateLabel(r.state) : s.final,
  ]
  const steps = labels.map((label, step) => ({
    label,
    completed: step === FINAL_STEP ? final : passed(step),
    error: step === FINAL_STEP && final && r.state !== 'finished',
  }))
  return { active, steps }
}

// shortId is the first 8 hex digits of a request id, as `envmgr packages
// pending` shows them.
export function shortId(id: string): string {
  return id.slice(0, 8)
}

// timeText shows a hub time in the browser's locale; a time that does not
// parse shows as a dash.
export function timeText(ts: unknown): string {
  if (typeof ts !== 'string' || ts === '') {
    return '—'
  }
  const d = new Date(ts)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString()
}
