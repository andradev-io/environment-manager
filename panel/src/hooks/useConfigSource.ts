import { useCallback, useEffect, useRef, useState } from 'react'
import { attachSource, configFailureOf, detachSource } from '../api/phaseG'
import type { AttachSourceRequest, ConfigFailure, DetachSourceResponse } from '../api/phaseG'
import type { AttachSourceResponse } from '../api/types'

// The outcome of one attach or detach: the hub's answer, or what failed.
export type ConfigOutcome<T> = { ok: true; answer: T } | { ok: false; failure: ConfigFailure }

export interface UseConfigSourceResult {
  pending: boolean
  // failure is the last call's, until the next call or clear.
  failure: ConfigFailure | null
  // attach and detach never throw. They resolve null when the call was
  // replaced or the component went away (nothing to show then).
  attach: (machine: string, profile: string, req: AttachSourceRequest) => Promise<ConfigOutcome<AttachSourceResponse> | null>
  detach: (machine: string, profile: string) => Promise<ConfigOutcome<DetachSourceResponse> | null>
  clear: () => void
}

// useConfigSource runs one config-server source change at a time (attach or
// detach) for a dialog, with its pending and failure state. A new call or
// unmounting aborts the one on its way.
export function useConfigSource(): UseConfigSourceResult {
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState<ConfigFailure | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => () => abortRef.current?.abort(), [])

  const run = useCallback(async <T,>(call: (signal: AbortSignal) => Promise<T>): Promise<ConfigOutcome<T> | null> => {
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    setPending(true)
    setFailure(null)
    try {
      const answer = await call(controller.signal)
      if (controller.signal.aborted) {
        return null
      }
      setPending(false)
      return { ok: true, answer }
    } catch (err) {
      if (controller.signal.aborted) {
        return null
      }
      const failed = configFailureOf(err)
      setFailure(failed)
      setPending(false)
      return { ok: false, failure: failed }
    }
  }, [])

  const attach = useCallback(
    (machine: string, profile: string, req: AttachSourceRequest) =>
      run((signal) => attachSource(machine, profile, req, signal)),
    [run],
  )

  const detach = useCallback(
    (machine: string, profile: string) => run((signal) => detachSource(machine, profile, signal)),
    [run],
  )

  const clear = useCallback(() => {
    abortRef.current?.abort()
    setPending(false)
    setFailure(null)
  }, [])

  return { pending, failure, attach, detach, clear }
}
