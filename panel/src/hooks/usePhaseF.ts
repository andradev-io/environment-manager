import { useCallback, useEffect, useRef, useState } from 'react'
import {
  cancelPackagesRequest,
  createPackagesRequest,
  fetchPackagesOptions,
  fetchPackagesRequest,
  fetchPackagesRequests,
  isOptionsAnswer,
  isPackageRequest,
  isRequestId,
  isValidSelection,
  newIdempotencyKey,
  packagesFailureOf,
  requestsOf,
  selectionOf,
  sendPackagesRequest,
} from '../api/phaseF'
import { isTotpCode } from '../api/phaseE'
import type {
  PackageRequest,
  PackagesFailure,
  PackagesOptionsResponse,
  PackagesSelection,
} from '../api/phaseF'

// Hooks of the Packages tab (admin panel phase F). The reads (list, one
// request) refresh themselves while a request is open; the actions (options,
// create, send, cancel) return their outcome, so the tab can show a banner
// and reload what changed. An action that a newer one replaced, or that
// ended after the tab went away, returns null and changes nothing on screen.

// PackagesAnswerFrom says who accepted a call, and so what its answer proves
// about the machine: 'options' and 'request' (a create or a send) were
// answered by the machine, which checks its grant, its privilege and its
// envmgr first (for a request also its role); 'cancel' by the machine for a
// request it has, which it cancels without those checks; 'hub' by the hub
// alone (the cancel of a held draft, which never reaches the machine).
export type PackagesAnswerFrom = 'options' | 'request' | 'cancel' | 'hub'

export type PackagesActionOutcome =
  | { ok: true; request: PackageRequest | null; from: PackagesAnswerFrom }
  | { ok: false; failure: PackagesFailure }

// The panel's poll interval while a request is open (design note section 9).
export const PACKAGES_POLL_MS = 5000

// The failure of an answer the panel refuses to read.
const INVALID_ANSWER: PackagesFailure = { status: 200, code: 'invalid_answer', message: '', name: null }

// useRunGuard numbers the runs of one hook: only the newest run of a mounted
// hook may change its state.
function useRunGuard() {
  const mounted = useRef(true)
  const seq = useRef(0)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  const begin = useCallback(() => {
    seq.current += 1
    return seq.current
  }, [])
  const isCurrent = useCallback((id: number) => mounted.current && id === seq.current, [])
  return { begin, isCurrent }
}

// ---------------------------------------------------------------------------
// Refreshing

// usePackagesPolling calls refresh every 5 seconds while poll holds and the
// page is visible, and whenever the window gets the focus back or the page
// becomes visible again.
export function usePackagesPolling(refresh: () => void, poll: boolean): void {
  useEffect(() => {
    const visible = () => document.visibilityState === 'visible'
    const onFocus = () => refresh()
    const onVisibility = () => {
      if (visible()) {
        refresh()
      }
    }
    window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onVisibility)
    const timer = poll
      ? window.setInterval(() => {
        if (visible()) {
          refresh()
        }
      }, PACKAGES_POLL_MS)
      : undefined
    return () => {
      window.removeEventListener('focus', onFocus)
      document.removeEventListener('visibilitychange', onVisibility)
      if (timer !== undefined) {
        window.clearInterval(timer)
      }
    }
  }, [refresh, poll])
}

// useRefresher runs one read: refresh always starts a new read (its answer
// replaces any older one still on the way); poll starts one only when none
// is on the way, so a slow hub is not asked again and again.
function useRefresher(read: () => Promise<void>) {
  const reading = useRef(0)
  const refresh = useCallback(async () => {
    reading.current += 1
    try {
      await read()
    } finally {
      reading.current -= 1
    }
  }, [read])
  const poll = useCallback(() => {
    if (reading.current === 0) {
      void refresh()
    }
  }, [refresh])
  return { refresh, poll }
}

// ---------------------------------------------------------------------------
// The list

export interface PackagesListFlow {
  requests: PackageRequest[]
  // loaded: a list answer arrived at least once.
  loaded: boolean
  failure: PackagesFailure | null
  refresh: () => Promise<void>
  poll: () => void
}

export function usePackagesRequests(machine: string): PackagesListFlow {
  const [requests, setRequests] = useState<PackageRequest[]>([])
  const [loaded, setLoaded] = useState(false)
  const [failure, setFailure] = useState<PackagesFailure | null>(null)
  const { begin, isCurrent } = useRunGuard()

  const read = useCallback(async () => {
    const run = begin()
    try {
      const res = await fetchPackagesRequests(machine)
      if (!isCurrent(run)) {
        return
      }
      setRequests(requestsOf(res))
      setLoaded(true)
      setFailure(null)
    } catch (err) {
      if (isCurrent(run)) {
        setFailure(packagesFailureOf(err))
      }
    }
  }, [machine, begin, isCurrent])
  const { refresh, poll } = useRefresher(read)

  useEffect(() => {
    void refresh()
  }, [refresh])

  return { requests, loaded, failure, refresh, poll }
}

// ---------------------------------------------------------------------------
// One request

export interface PackagesRequestFlow {
  request: PackageRequest | null
  failure: PackagesFailure | null
  refresh: () => Promise<void>
  poll: () => void
  // show puts an answer the tab already has (send, cancel) on screen at once.
  show: (r: PackageRequest) => void
}

// usePackagesRequest reads one request; mount it once per request id.
export function usePackagesRequest(machine: string, id: string): PackagesRequestFlow {
  const [request, setRequest] = useState<PackageRequest | null>(null)
  const [failure, setFailure] = useState<PackagesFailure | null>(null)
  const { begin, isCurrent } = useRunGuard()

  const read = useCallback(async () => {
    if (!isRequestId(id)) {
      return
    }
    const run = begin()
    try {
      const res = await fetchPackagesRequest(machine, id)
      if (!isCurrent(run)) {
        return
      }
      if (isPackageRequest(res) && res.id === id) {
        setRequest(res)
        setFailure(null)
      } else {
        setFailure(INVALID_ANSWER)
      }
    } catch (err) {
      if (isCurrent(run)) {
        setFailure(packagesFailureOf(err))
      }
    }
  }, [machine, id, begin, isCurrent])
  const { refresh, poll } = useRefresher(read)

  useEffect(() => {
    void refresh()
  }, [refresh])

  const show = useCallback((r: PackageRequest) => {
    if (isPackageRequest(r) && r.id === id) {
      begin()
      setRequest(r)
      setFailure(null)
    }
  }, [id, begin])

  return { request, failure, refresh, poll, show }
}

// ---------------------------------------------------------------------------
// Options

export interface PackagesOptionsFlow {
  options: PackagesOptionsResponse | null
  loading: boolean
  failure: PackagesFailure | null
  load: () => Promise<PackagesActionOutcome | null>
}

// usePackagesOptions asks the machine for its groups and catalog names; the
// tab loads them each time the request form opens.
export function usePackagesOptions(machine: string): PackagesOptionsFlow {
  const [options, setOptions] = useState<PackagesOptionsResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [failure, setFailure] = useState<PackagesFailure | null>(null)
  const { begin, isCurrent } = useRunGuard()

  const load = useCallback(async (): Promise<PackagesActionOutcome | null> => {
    const run = begin()
    setOptions(null)
    setFailure(null)
    setLoading(true)
    try {
      const res = await fetchPackagesOptions(machine)
      if (!isCurrent(run)) {
        return null
      }
      setLoading(false)
      if (!isOptionsAnswer(res)) {
        setFailure(INVALID_ANSWER)
        return { ok: false, failure: INVALID_ANSWER }
      }
      setOptions(res)
      return { ok: true, request: null, from: 'options' }
    } catch (err) {
      if (!isCurrent(run)) {
        return null
      }
      const f = packagesFailureOf(err)
      setFailure(f)
      setLoading(false)
      return { ok: false, failure: f }
    }
  }, [machine, begin, isCurrent])

  return { options, loading, failure, load }
}

// ---------------------------------------------------------------------------
// Create, send and cancel

export interface PackagesWriteState {
  running: boolean
  failure: PackagesFailure | null
  reset: () => void
}

// useWrite runs one kind of create, send or cancel. Each call carries an
// Idempotency-Key. After a call that got no answer (status 0: it may or may
// not have reached the hub), the same request again reuses its key, so the
// hub replays the answer it stored instead of acting twice; any other call
// gets a new key, since the hub refuses a key reused for another request.
function useWrite() {
  const [running, setRunning] = useState(false)
  const [failure, setFailure] = useState<PackagesFailure | null>(null)
  const { begin, isCurrent } = useRunGuard()
  const unanswered = useRef<{ fingerprint: string; key: string } | null>(null)

  // from: who answers when the call is accepted. asked: the names this
  // request asks for; an unknown_package answer names its package only when
  // it is one of them.
  const run = useCallback(async (
    fingerprint: string,
    call: (key: string) => Promise<unknown>,
    from: PackagesAnswerFrom,
    asked: readonly string[],
  ): Promise<PackagesActionOutcome | null> => {
    const last = unanswered.current
    const key = last !== null && last.fingerprint === fingerprint ? last.key : newIdempotencyKey()
    const id = begin()
    setRunning(true)
    setFailure(null)
    try {
      const res = await call(key)
      unanswered.current = null
      if (!isCurrent(id)) {
        return null
      }
      setRunning(false)
      return { ok: true, request: isPackageRequest(res) ? res : null, from }
    } catch (err) {
      const raw = packagesFailureOf(err)
      unanswered.current = raw.status === 0 ? { fingerprint, key } : null
      if (!isCurrent(id)) {
        return null
      }
      const f = raw.name !== null && !asked.includes(raw.name) ? { ...raw, name: null } : raw
      setFailure(f)
      setRunning(false)
      return { ok: false, failure: f }
    }
  }, [begin, isCurrent])

  const reset = useCallback(() => {
    begin()
    setRunning(false)
    setFailure(null)
  }, [begin])

  return { running, failure, run, reset }
}

export interface PackagesCreateFlow extends PackagesWriteState {
  create: (selection: PackagesSelection, totpCode: string) => Promise<PackagesActionOutcome | null>
}

// usePackagesCreate sends a new request to the machine. Nothing is sent
// without a valid selection and a well-formed code.
export function usePackagesCreate(machine: string): PackagesCreateFlow {
  const { running, failure, run, reset } = useWrite()
  const create = useCallback(async (selection: PackagesSelection, totpCode: string) => {
    if (!isValidSelection(selection) || !isTotpCode(totpCode)) {
      return null
    }
    const fingerprint = JSON.stringify(['create', machine, selection.kind, selection.names, totpCode])
    const asked = selection.kind === 'names' ? selection.names : []
    return run(fingerprint, (key) => createPackagesRequest(machine, selection, totpCode, key), 'request', asked)
  }, [machine, run])
  return { running, failure, reset, create }
}

export interface PackagesSendFlow extends PackagesWriteState {
  send: (request: PackageRequest, totpCode: string) => Promise<PackagesActionOutcome | null>
}

// usePackagesSend sends a held request (a token's draft) to the machine.
export function usePackagesSend(machine: string): PackagesSendFlow {
  const { running, failure, run, reset } = useWrite()
  const send = useCallback(async (request: PackageRequest, totpCode: string) => {
    if (!isRequestId(request.id) || request.state !== 'held' || !isTotpCode(totpCode)) {
      return null
    }
    const spec = selectionOf(request.spec)
    const asked = spec !== null && spec.kind === 'names' ? spec.names : []
    const fingerprint = JSON.stringify(['send', machine, request.id, totpCode])
    return run(fingerprint, (key) => sendPackagesRequest(machine, request.id, totpCode, key), 'request', asked)
  }, [machine, run])
  return { running, failure, reset, send }
}

export interface PackagesCancelFlow extends PackagesWriteState {
  cancel: (request: PackageRequest) => Promise<PackagesActionOutcome | null>
}

// usePackagesCancel cancels a request that is not running: a held draft on
// the hub, any other on the machine.
export function usePackagesCancel(machine: string): PackagesCancelFlow {
  const { running, failure, run, reset } = useWrite()
  const cancel = useCallback(async (request: PackageRequest) => {
    if (!isRequestId(request.id)) {
      return null
    }
    const fingerprint = JSON.stringify(['cancel', machine, request.id])
    const from: PackagesAnswerFrom = request.state === 'held' ? 'hub' : 'cancel'
    return run(fingerprint, (key) => cancelPackagesRequest(machine, request.id, key), from, [])
  }, [machine, run])
  return { running, failure, reset, cancel }
}
