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

// stageOf is the step of a request that has not ended; a state the panel
// does not know (an inherited key such as "constructor" included) is on the
// first step.
function stageOf(state: string): number {
  return Object.prototype.hasOwnProperty.call(STAGE, state) ? STAGE[state] : 0
}

// hasInstallSteps says whether a plan had something to approve: at least one
// install step (false when the plan does not say).
function hasInstallSteps(plan: PackageRequest['plan']): boolean {
  const install: unknown = plan?.steps?.install
  return typeof install === 'number' && Number.isFinite(install) && install > 0
}

type SentFacts = Pick<PackageRequest, 'state' | 'draftedBy' | 'lastHeardAt'>

// neverSent says a request stayed a held draft on the hub: it is held, or it
// is a token's draft that ended without a send (cancelled from the panel,
// its token revoked, the grant removed, or expired after 24 hours). The hub
// sets lastHeardAt when it sends a request and never before, so a draft
// that ended without one never reached the machine.
export function neverSent(r: SentFacts): boolean {
  if (r.state === 'held') {
    return true
  }
  const heard = typeof r.lastHeardAt === 'string' && r.lastHeardAt !== ''
  return isFinalState(r.state) && typeof r.draftedBy === 'string' && r.draftedBy !== '' && !heard
}

// requestStepper lays a request on its five steps: requested (or held),
// planning, waiting for approval at the machine, running, and the end. A
// request that has ended shows only the steps it is known to have passed: it
// was requested unless it ended as a held draft (neverSent), it ran when a
// person approved it (approved), it waited for approval when it ran or its
// plan had install steps (a plan without one ends at once: nothing to
// install, needs a person, or a failed check), and it was planned when it
// has a plan or waited for approval.
export function requestStepper(r: Pick<PackageRequest, 'state' | 'approved' | 'plan' | 'draftedBy' | 'lastHeardAt'>): StepperView {
  const s = contentPhaseF.stepper
  const final = isFinalState(r.state)
  const active = final ? FINAL_STEP : stageOf(r.state)
  const held = neverSent(r)
  const ran = r.approved === true
  const waited = ran || hasInstallSteps(r.plan)
  const planned = waited || (r.plan !== null && r.plan !== undefined)
  const passedWhenFinal = [!held, planned, waited, ran]
  const passed = (step: number) => (final ? passedWhenFinal[step] : step < active)
  const labels = [
    held ? s.held : s.requested,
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
