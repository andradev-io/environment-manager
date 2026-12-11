import type { Delivery, DeliveryStatus } from './phaseD'

// The hub's delivery log lists one record per ATTEMPT, and every attempt of
// one delivery shares the delivery id. The panel shows deliveries, so it
// folds the attempt records first: the latest attempt gives the state.

export interface DeliverySummary {
  id: string
  event: string
  // The latest attempt's status, its HTTP status and when it ran.
  status: string
  httpStatus?: number
  ts: string
  // Attempts made so far: the latest attempt number (older attempt records
  // may already have rotated out of the log).
  attempts: number
  // The most recent error of any attempt (a delivered delivery may show
  // why an earlier attempt failed).
  lastError?: string
  // When the next attempt runs; set only while the delivery is pending.
  nextRetryAt?: string
  resendOf?: string
}

function timeOf(ts: string): number {
  const t = Date.parse(ts)
  return Number.isNaN(t) ? 0 : t
}

// newestFirst orders attempt records: a higher attempt number is newer, the
// timestamp breaks ties.
function newestFirst(a: Delivery, b: Delivery): number {
  if (a.attempt !== b.attempt) {
    return b.attempt - a.attempt
  }
  return timeOf(b.ts) - timeOf(a.ts)
}

function summarize(id: string, attempts: Delivery[]): DeliverySummary {
  const ordered = [...attempts].sort(newestFirst)
  const latest = ordered[0]
  return {
    id,
    event: latest.event,
    status: latest.status,
    httpStatus: latest.httpStatus || undefined,
    ts: latest.ts,
    attempts: latest.attempt,
    lastError: ordered.find((a) => a.error)?.error,
    nextRetryAt: latest.status === 'pending' ? latest.nextRetryAt || undefined : undefined,
    resendOf: ordered.find((a) => a.resendOf)?.resendOf,
  }
}

// groupDeliveries folds attempt records into one summary per delivery id,
// newest delivery first.
export function groupDeliveries(attempts: readonly Delivery[]): DeliverySummary[] {
  const byId = new Map<string, Delivery[]>()
  for (const attempt of attempts) {
    const list = byId.get(attempt.id)
    if (list) {
      list.push(attempt)
    } else {
      byId.set(attempt.id, [attempt])
    }
  }
  const summaries = Array.from(byId, ([id, list]) => summarize(id, list))
  return summaries.sort((a, b) => timeOf(b.ts) - timeOf(a.ts) || a.id.localeCompare(b.id))
}

const SEND_AGAIN_STATUSES: readonly DeliveryStatus[] = ['delivered', 'failed']

// canSendAgain: a delivery can be sent again once it is finished (delivered
// or failed). A pending one is still inside its own retry chain, and sending
// it again would deliver the event twice.
export function canSendAgain(summary: DeliverySummary): boolean {
  return (SEND_AGAIN_STATUSES as readonly string[]).includes(summary.status)
}
