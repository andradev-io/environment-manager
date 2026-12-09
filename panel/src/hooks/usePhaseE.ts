import { useCallback, useEffect, useRef, useState } from 'react'
import {
  DOTFILES_CHANGE_OPS,
  changedDotfilesEntries,
  dotfilesFailureOf,
  entriesOf,
  fetchDotfilesPlan,
  fetchDotfilesStatus,
  isTotpCode,
  isUsablePlan,
  linkDotfiles,
  planChangedPlan,
  pullDotfiles,
  stoppedEntries,
  unlinkDotfiles,
} from '../api/phaseE'
import type {
  DotfilesEntry,
  DotfilesFailure,
  DotfilesLinkResponse,
  DotfilesMode,
  DotfilesPlanResponse,
  DotfilesPullResponse,
  DotfilesStatusResponse,
  DotfilesUnlinkResponse,
} from '../api/phaseE'

// Hooks of the Dotfiles tab (admin panel phase E). Each one runs one kind of
// dotfiles call for one machine and keeps its answer, whether it is running,
// and how it failed. Every action returns its outcome, so the tab can show a
// state banner and refresh the machine after a change; an action that a
// newer one replaced, or that ended after the tab went away, returns null and
// changes nothing on screen.

// A failed outcome says mayHaveChanged when a real write (link, pull,
// unlink) failed in a way that leaves its effect unknown: the machine may
// have changed in part, so the tab refreshes what it shows of it.
export type DotfilesOutcome =
  | { ok: true; changed: boolean }
  | { ok: false; failure: DotfilesFailure; mayHaveChanged: boolean }

// The failure of an answer the panel refuses to read (a plan without a
// usable plan id): shown as the hub's invalid_answer text.
const INVALID_ANSWER: DotfilesFailure = { status: 200, code: 'invalid_answer', message: '' }

// Codes of a real write whose effect is unknown: the machine ran out of time
// or was stopped (part may be done), sent an answer the hub refused or a
// failure the hub has no code for, or git pull failed or was killed part way.
const UNKNOWN_OUTCOME_CODES: ReadonlySet<string> = new Set(['timeout', 'stopped', 'invalid_answer', 'failed', 'git_failed', 'git_timeout'])

// NOT_DELIVERED is the hub's 504 for a dotfiles job no poll took within its
// queue wait: the hub claimed the job back before the machine saw it, so
// nothing ran there (design note section 5, decision 29).
const NOT_DELIVERED = 'not_delivered'

// mayHaveRun reports whether a real write that failed this way may still
// have changed the machine: one of the codes above, any other 5xx answer, or
// no answer at all (status 0: the request may have reached the hub). Every
// other failure is a refusal before anything ran (a 4xx, a 409 with a code,
// a 504 not_delivered).
function mayHaveRun(f: DotfilesFailure): boolean {
  if (f.code === NOT_DELIVERED) {
    return false
  }
  return f.status === 0 || f.status >= 500 || (f.code !== null && UNKNOWN_OUTCOME_CODES.has(f.code))
}

// A failure of a read (status, plan, a dry run): it changed nothing.
function readFailure(f: DotfilesFailure): DotfilesOutcome {
  return { ok: false, failure: f, mayHaveChanged: false }
}

// A failure of a real write.
function writeFailure(f: DotfilesFailure): DotfilesOutcome {
  return { ok: false, failure: f, mayHaveChanged: mayHaveRun(f) }
}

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

const CHANGE_OPS: readonly string[] = DOTFILES_CHANGE_OPS

// changedByEntries reports whether a real link or unlink answer lists an
// entry whose op changed the machine.
function changedByEntries(answer: { entries?: DotfilesLinkResponse['entries'] }): boolean {
  return entriesOf(answer).some((e) => e.op !== undefined && CHANGE_OPS.includes(e.op))
}

// ---------------------------------------------------------------------------
// Status

export interface DotfilesStatusFlow {
  status: DotfilesStatusResponse | null
  loading: boolean
  failure: DotfilesFailure | null
  // stale: the machine changed after this status was taken.
  stale: boolean
  check: () => Promise<DotfilesOutcome | null>
  markStale: () => void
}

export function useDotfilesStatus(machine: string): DotfilesStatusFlow {
  const [status, setStatus] = useState<DotfilesStatusResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [failure, setFailure] = useState<DotfilesFailure | null>(null)
  const [stale, setStale] = useState(false)
  const { begin, isCurrent } = useRunGuard()

  const check = useCallback(async (): Promise<DotfilesOutcome | null> => {
    const id = begin()
    setLoading(true)
    setFailure(null)
    try {
      const res = await fetchDotfilesStatus(machine)
      if (!isCurrent(id)) {
        return null
      }
      setStatus(res)
      setStale(false)
      setLoading(false)
      return { ok: true, changed: false }
    } catch (err) {
      if (!isCurrent(id)) {
        return null
      }
      const f = dotfilesFailureOf(err)
      setFailure(f)
      setLoading(false)
      return readFailure(f)
    }
  }, [machine, begin, isCurrent])

  const markStale = useCallback(() => {
    setStale(true)
  }, [])

  return { status, loading, failure, stale, check, markStale }
}

// ---------------------------------------------------------------------------
// Pull

export interface DotfilesPullFlow {
  result: DotfilesPullResponse | null
  loading: boolean
  failure: DotfilesFailure | null
  pull: () => Promise<DotfilesOutcome | null>
  reset: () => void
}

export function useDotfilesPull(machine: string): DotfilesPullFlow {
  const [result, setResult] = useState<DotfilesPullResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [failure, setFailure] = useState<DotfilesFailure | null>(null)
  const { begin, isCurrent } = useRunGuard()

  const pull = useCallback(async (): Promise<DotfilesOutcome | null> => {
    const id = begin()
    setLoading(true)
    setFailure(null)
    setResult(null)
    try {
      const res = await pullDotfiles(machine)
      if (!isCurrent(id)) {
        return null
      }
      setResult(res)
      setLoading(false)
      // HEAD moved: in link mode the linked files show the new content.
      const moved = res.changed === true || (!!res.pulled && res.pulled.from !== res.pulled.to)
      return { ok: true, changed: moved }
    } catch (err) {
      if (!isCurrent(id)) {
        return null
      }
      const f = dotfilesFailureOf(err)
      setFailure(f)
      setLoading(false)
      // git_failed, git_timeout, a timeout: the pull may have moved HEAD.
      return writeFailure(f)
    }
  }, [machine, begin, isCurrent])

  const reset = useCallback(() => {
    begin()
    setResult(null)
    setFailure(null)
    setLoading(false)
  }, [begin])

  return { result, loading, failure, pull, reset }
}

// ---------------------------------------------------------------------------
// Plan and link

// PlanNotice says why the dialog shows the plan it shows: 'changed' after a
// link answered plan_changed with the new plan (the rows in `changed`
// differ from the plan seen before), 'stale' when the plan was dropped
// because the machine may have changed (show it again to link).
export type PlanNotice = 'changed' | 'stale' | null

export interface DotfilesPlanFlow {
  mode: DotfilesMode
  plan: DotfilesPlanResponse | null
  changed: ReadonlySet<string>
  notice: PlanNotice
  result: DotfilesLinkResponse | null
  loading: 'plan' | 'link' | null
  failure: DotfilesFailure | null
  // partial: what a link that was stopped (504 stopped) did before its time
  // ran out, as far as its answer says; empty otherwise.
  partial: readonly DotfilesEntry[]
  load: (mode: DotfilesMode) => Promise<DotfilesOutcome | null>
  link: (totpCode: string) => Promise<DotfilesOutcome | null>
  reset: () => void
}

const NO_KEYS: ReadonlySet<string> = new Set()
const NO_ENTRIES: readonly DotfilesEntry[] = []

export function useDotfilesPlan(machine: string): DotfilesPlanFlow {
  const [mode, setMode] = useState<DotfilesMode>('link')
  const [plan, setPlan] = useState<DotfilesPlanResponse | null>(null)
  const [changed, setChanged] = useState<ReadonlySet<string>>(NO_KEYS)
  const [notice, setNotice] = useState<PlanNotice>(null)
  const [result, setResult] = useState<DotfilesLinkResponse | null>(null)
  const [loading, setLoading] = useState<'plan' | 'link' | null>(null)
  const [failure, setFailure] = useState<DotfilesFailure | null>(null)
  const [partial, setPartial] = useState<readonly DotfilesEntry[]>(NO_ENTRIES)
  const { begin, isCurrent } = useRunGuard()

  const load = useCallback(async (next: DotfilesMode): Promise<DotfilesOutcome | null> => {
    const id = begin()
    setMode(next)
    setPlan(null)
    setChanged(NO_KEYS)
    setNotice(null)
    setResult(null)
    setFailure(null)
    setPartial(NO_ENTRIES)
    setLoading('plan')
    try {
      const res = await fetchDotfilesPlan(machine, next)
      if (!isCurrent(id)) {
        return null
      }
      setLoading(null)
      if (!isUsablePlan(res, next)) {
        // Never offer a link on a plan the panel cannot read.
        setFailure(INVALID_ANSWER)
        return readFailure(INVALID_ANSWER)
      }
      setPlan(res)
      return { ok: true, changed: false }
    } catch (err) {
      if (!isCurrent(id)) {
        return null
      }
      const f = dotfilesFailureOf(err)
      setFailure(f)
      setLoading(null)
      return readFailure(f)
    }
  }, [machine, begin, isCurrent])

  const link = useCallback(async (totpCode: string): Promise<DotfilesOutcome | null> => {
    const shown = plan
    // Nothing is sent without a usable plan and a well-formed code, so every
    // failure below comes from a request that was sent.
    if (shown === null || !isUsablePlan(shown, mode) || !isTotpCode(totpCode)) {
      return null
    }
    const id = begin()
    setLoading('link')
    setFailure(null)
    setNotice(null)
    setPartial(NO_ENTRIES)
    try {
      const res = await linkDotfiles(machine, { planId: shown.planId, mode, totpCode })
      if (!isCurrent(id)) {
        return null
      }
      setResult(res)
      setLoading(null)
      const counted = typeof res.counts?.changed === 'number' && res.counts.changed > 0
      return { ok: true, changed: counted || changedByEntries(res) }
    } catch (err) {
      if (!isCurrent(id)) {
        return null
      }
      const f = dotfilesFailureOf(err)
      setLoading(null)
      const next = planChangedPlan(err, mode)
      if (next !== null) {
        // The machine refused the old plan and sent the new one: show it,
        // mark what differs, and ask for a new code.
        setChanged(changedDotfilesEntries(entriesOf(shown), entriesOf(next)))
        setPlan(next)
        setNotice('changed')
        return readFailure(f)
      }
      setFailure(f)
      setPartial(stoppedEntries(err))
      if (mayHaveRun(f) || f.code === 'plan_changed') {
        // The link may have run in part (or the plan changed and no usable
        // new plan came with it): the plan may no longer be the machine's,
        // so drop it.
        setPlan(null)
        setChanged(NO_KEYS)
        setNotice('stale')
      }
      return writeFailure(f)
    }
  }, [machine, mode, plan, begin, isCurrent])

  const reset = useCallback(() => {
    begin()
    setPlan(null)
    setChanged(NO_KEYS)
    setNotice(null)
    setResult(null)
    setFailure(null)
    setPartial(NO_ENTRIES)
    setLoading(null)
  }, [begin])

  return { mode, plan, changed, notice, result, loading, failure, partial, load, link, reset }
}

// ---------------------------------------------------------------------------
// Unlink

// UnlinkNotice: 'stale' when the dry run was dropped because a real unlink
// may have run in part (run the dry run again to unlink).
export type UnlinkNotice = 'stale' | null

export interface DotfilesUnlinkFlow {
  preview: DotfilesUnlinkResponse | null
  result: DotfilesUnlinkResponse | null
  loading: 'preview' | 'unlink' | null
  failure: DotfilesFailure | null
  notice: UnlinkNotice
  // partial: what a real unlink that was stopped (504 stopped) did before
  // its time ran out, as far as its answer says; empty otherwise.
  partial: readonly DotfilesEntry[]
  // start runs the dry run; confirm the real unlink after it.
  start: () => Promise<DotfilesOutcome | null>
  confirm: () => Promise<DotfilesOutcome | null>
  reset: () => void
}

export function useDotfilesUnlink(machine: string): DotfilesUnlinkFlow {
  const [preview, setPreview] = useState<DotfilesUnlinkResponse | null>(null)
  const [result, setResult] = useState<DotfilesUnlinkResponse | null>(null)
  const [loading, setLoading] = useState<'preview' | 'unlink' | null>(null)
  const [failure, setFailure] = useState<DotfilesFailure | null>(null)
  const [notice, setNotice] = useState<UnlinkNotice>(null)
  const [partial, setPartial] = useState<readonly DotfilesEntry[]>(NO_ENTRIES)
  const { begin, isCurrent } = useRunGuard()

  const start = useCallback(async (): Promise<DotfilesOutcome | null> => {
    const id = begin()
    setPreview(null)
    setResult(null)
    setFailure(null)
    setNotice(null)
    setPartial(NO_ENTRIES)
    setLoading('preview')
    try {
      const res = await unlinkDotfiles(machine, true)
      if (!isCurrent(id)) {
        return null
      }
      setPreview(res)
      setLoading(null)
      return { ok: true, changed: false }
    } catch (err) {
      if (!isCurrent(id)) {
        return null
      }
      const f = dotfilesFailureOf(err)
      setFailure(f)
      setLoading(null)
      return readFailure(f)
    }
  }, [machine, begin, isCurrent])

  const confirm = useCallback(async (): Promise<DotfilesOutcome | null> => {
    // Only an answered dry run (dryRun exactly true) leads to a real unlink.
    if (preview === null || preview.dryRun !== true) {
      return null
    }
    const id = begin()
    setFailure(null)
    setPartial(NO_ENTRIES)
    setLoading('unlink')
    try {
      const res = await unlinkDotfiles(machine, false)
      if (!isCurrent(id)) {
        return null
      }
      setResult(res)
      setLoading(null)
      return { ok: true, changed: changedByEntries(res) }
    } catch (err) {
      if (!isCurrent(id)) {
        return null
      }
      const f = dotfilesFailureOf(err)
      setFailure(f)
      setPartial(stoppedEntries(err))
      setLoading(null)
      if (mayHaveRun(f)) {
        // The unlink may have run in part: the dry run no longer says what
        // another unlink would do, so drop it.
        setPreview(null)
        setNotice('stale')
      }
      return writeFailure(f)
    }
  }, [machine, preview, begin, isCurrent])

  const reset = useCallback(() => {
    begin()
    setPreview(null)
    setResult(null)
    setFailure(null)
    setNotice(null)
    setPartial(NO_ENTRIES)
    setLoading(null)
  }, [begin])

  return { preview, result, loading, failure, notice, partial, start, confirm, reset }
}
