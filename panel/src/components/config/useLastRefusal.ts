import { useState } from 'react'
import { machineSnapshot, nextRefusal, refusalCode } from './sourceView'
import type { LastRefusal, MachineSnapshotInput } from './sourceView'

export interface LastRefusalState {
  // lastCode is the lasting refusal that still counts for the machine as
  // it is shown now, or null.
  lastCode: string | null
  // noteFailure keeps a failed attach's or detach's code, tied to the
  // machine state shown when the call was made.
  noteFailure: (failureCode: string | null | undefined) => void
  // clear forgets the refusal after a successful attach or detach.
  clear: () => void
}

// useLastRefusal keeps the last lasting refusal (not_granted, read_only,
// unknown_operation, secret_profile) of a machine, and drops it once the
// hub shows that machine in another state, so fixing the machine and
// reading it again lifts the banner without a successful call. Dropped for
// good: the machine showing the old state again later does not bring it back.
export function useLastRefusal(input: MachineSnapshotInput): LastRefusalState {
  const [refusal, setRefusal] = useState<LastRefusal | null>(null)
  const snapshot = machineSnapshot(input)
  // React's "adjust state when a prop changes" pattern: compared and reset
  // during render, so no frame shows the stale banner.
  if (refusal !== null && refusal.snapshot !== snapshot) {
    setRefusal(null)
  }
  return {
    lastCode: refusalCode(refusal, snapshot),
    noteFailure: (failureCode) => setRefusal((prev) => nextRefusal(prev, failureCode, snapshot)),
    clear: () => setRefusal(null),
  }
}
