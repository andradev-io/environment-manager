import { useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { ApiError } from '../../api/http'
import {
  SETUP_ERROR_CODES,
  SetupApiError,
  cancelSetup,
  finishSetup,
  getSetupStatus,
  getSetupTotp,
  newSetupCodes,
  setupAccount,
  startSetup,
  verifySetup,
} from '../../api/setup'
import type { SetupStatusResponse, SetupTotpResponse } from '../../api/types'
import type { LoginRedirectState } from '../layout/ProtectedRoute'
import { contentSetup } from '../../contentSetup'
import { useAuth } from '../../hooks/useAuth'
import type { ConfigServersState } from '../../pages/ConfigServers'

// SetupView is what the setup page shows. The TOTP secret, its URI and
// matrix, and the recovery codes live only here, in component state: never
// in browser storage, the URL or the history state, and gone when the
// stage changes or the page unmounts.
export type SetupView =
  | { kind: 'loading' }
  | { kind: 'refused'; reason: 'expired' | 'disabled' | 'off' }
  | { kind: 'adminExists' }
  | { kind: 'failed' }
  | { kind: 'code'; sessionEnded: boolean }
  | { kind: 'account' }
  | { kind: 'verify'; totp: SetupTotpResponse }
  // codes is null after a reload: the hub never sends a set twice.
  | { kind: 'codes'; codes: string[] | null }

// StageError is the inline error of the stage on screen; retry is set for
// a refusal the person may simply repeat (setup_busy on finish).
export interface StageError {
  text: string
  retry?: () => void
}

export interface SetupFlow {
  view: SetupView
  loopback: boolean
  busy: boolean
  error: StageError | null
  start: (code: string) => void
  account: (username: string, password: string) => void
  verify: (totpCode: string) => void
  back: () => void
  showNewCodes: () => void
  finish: () => void
  startOver: () => void
  reload: () => void
  signIn: () => void
}

const STAGES: ReadonlyArray<SetupView['kind']> = ['code', 'account', 'verify', 'codes']

const REFUSALS: Readonly<Record<string, 'expired' | 'disabled' | 'off'>> = {
  [SETUP_ERROR_CODES.expired]: 'expired',
  [SETUP_ERROR_CODES.disabled]: 'disabled',
  [SETUP_ERROR_CODES.off]: 'off',
}

// refusalView is the page a refusal leads to, whatever step met it: a 404
// or admin_exists (an admin exists now), the closed setup states, or a
// setup session that ended (back to the code).
function refusalView(err: ApiError): SetupView | undefined {
  if (err.status === 404 || err.code === SETUP_ERROR_CODES.adminExists) {
    return { kind: 'adminExists' }
  }
  if (err.status === 410 && err.code && REFUSALS[err.code]) {
    return { kind: 'refused', reason: REFUSALS[err.code] }
  }
  if (err.code === SETUP_ERROR_CODES.session) {
    return { kind: 'code', sessionEnded: true }
  }
  return undefined
}

function lockedMinutes(err: ApiError): number {
  const seconds = err instanceof SetupApiError && err.retryAfter !== undefined ? err.retryAfter : 15 * 60
  return Math.max(1, Math.ceil(seconds / 60))
}

// StageText gives the error of a refusal that belongs to one step;
// undefined leaves it to the shared rules.
type StageText = (err: ApiError) => StageError | undefined

const startText: StageText = (err) => {
  if (err.status === 429) {
    return { text: contentSetup.refusal.locked(lockedMinutes(err)) }
  }
  return err.status === 401 && !err.code ? { text: err.message } : undefined
}

// The account step's 400s are the hub's fixed rule texts, its 429 the
// fixed "another setup step is running" text.
const accountText: StageText = (err) => (err.status === 400 || err.status === 429 ? { text: err.message } : undefined)

const verifyText: StageText = (err) => (err.status === 401 && !err.code ? { text: contentSetup.verify.wrongCode } : undefined)

type StatusOutcome = { status: SetupStatusResponse } | { error: unknown }

async function fetchStatus(): Promise<StatusOutcome> {
  try {
    return { status: await getSetupStatus() }
  } catch (error) {
    return { error }
  }
}

export function useSetupFlow(): SetupFlow {
  const { adoptSession, leaveSetup } = useAuth()
  const navigate = useNavigate()
  const [view, setView] = useState<SetupView>({ kind: 'loading' })
  const [loopback, setLoopback] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<StageError | null>(null)
  // stageShown says whether a setup stage is on screen: a 404 then means
  // someone else created the admin; before one, the admin simply exists.
  const stageShown = useRef(false)
  // loads counts status loads; only the latest one's answer is used.
  const loads = useRef(0)

  const show = useCallback((next: SetupView) => {
    stageShown.current = STAGES.includes(next.kind)
    setError(null)
    setView(next)
  }, [])

  // goToLogin leaves the setup for the login page (leaveSetup keeps a
  // signed-in panel signed in, and Login sends it on to the machines).
  const goToLogin = useCallback((state?: LoginRedirectState) => {
    leaveSetup()
    navigate('/login', { replace: true, state })
  }, [leaveSetup, navigate])

  const fail = useCallback((err: unknown, stageText?: StageText) => {
    if (!(err instanceof ApiError)) {
      setError({ text: contentSetup.refusal.failed })
      return
    }
    const own = stageText?.(err)
    if (own) {
      setError(own)
      return
    }
    const next = refusalView(err)
    if (next) {
      show(next)
      return
    }
    setError({ text: contentSetup.refusal.failed })
  }, [show])

  const showStatus = useCallback(async (status: SetupStatusResponse) => {
    if (status.state !== 'open') {
      show({ kind: 'refused', reason: status.state })
      return
    }
    setLoopback(status.loopback !== false)
    if (status.stage === 'account') {
      show({ kind: 'account' })
    } else if (status.stage === 'verify') {
      show({ kind: 'verify', totp: await getSetupTotp() })
    } else if (status.stage === 'codes') {
      show({ kind: 'codes', codes: null })
    } else {
      show({ kind: 'code', sessionEnded: false })
    }
  }, [show])

  const loadFailed = useCallback((err: unknown) => {
    if (err instanceof ApiError && err.status === 404 && !stageShown.current) {
      goToLogin()
      return
    }
    show((err instanceof ApiError && refusalView(err)) || { kind: 'failed' })
  }, [goToLogin, show])

  const applyStatus = useCallback(async (outcome: StatusOutcome) => {
    if ('error' in outcome) {
      loadFailed(outcome.error)
      return
    }
    try {
      await showStatus(outcome.status)
    } catch (err) {
      loadFailed(err)
    }
  }, [showStatus, loadFailed])

  // load reads the hub's setup state again (Try again, a stage mismatch).
  const load = useCallback(async () => {
    const seq = ++loads.current
    const outcome = await fetchStatus()
    if (seq === loads.current) {
      await applyStatus(outcome)
    }
  }, [applyStatus])

  useEffect(() => {
    // An answer that comes after the page is gone, or after a newer load,
    // is dropped.
    let active = true
    const seq = ++loads.current
    void (async () => {
      const outcome = await fetchStatus()
      if (active && seq === loads.current) {
        await applyStatus(outcome)
      }
    })()
    return () => {
      active = false
    }
  }, [applyStatus])

  // run is one step: busy while it runs, its error on failure, and a stage
  // mismatch (another tab moved the session on) read again from the hub.
  const run = useCallback(async (step: () => Promise<void>, stageText?: StageText) => {
    setBusy(true)
    setError(null)
    try {
      await step()
    } catch (err) {
      if (err instanceof ApiError && err.code === SETUP_ERROR_CODES.stage) {
        await load()
      } else {
        fail(err, stageText)
      }
    } finally {
      setBusy(false)
    }
  }, [fail, load])

  const start = useCallback((code: string) => {
    void run(async () => {
      await startSetup(code.trim())
      show({ kind: 'account' })
    }, startText)
  }, [run, show])

  const account = useCallback((username: string, password: string) => {
    void run(async () => {
      show({ kind: 'verify', totp: await setupAccount(username, password) })
    }, accountText)
  }, [run, show])

  const verify = useCallback((totpCode: string) => {
    void run(async () => {
      const answer = await verifySetup(totpCode)
      show({ kind: 'codes', codes: answer.recoveryCodes })
    }, verifyText)
  }, [run, show])

  const back = useCallback(() => show({ kind: 'account' }), [show])

  const showNewCodes = useCallback(() => {
    void run(async () => {
      const answer = await newSetupCodes()
      show({ kind: 'codes', codes: answer.recoveryCodes })
    })
  }, [run, show])

  const finish = useCallback(() => {
    const once = (): void => {
      void run(async () => {
        const answer = await finishSetup()
        if (answer.signInRequired || !answer.csrfToken) {
          goToLogin({ notice: 'admin_created' })
          return
        }
        adoptSession(answer.username)
        // The optional last step: add a config server, in the new session.
        const state: ConfigServersState = { firstRun: true }
        navigate('/config-servers', { replace: true, state })
      }, (err) => (err.code === SETUP_ERROR_CODES.busy ? { text: err.message, retry: once } : undefined))
    }
    once()
  }, [run, goToLogin, adoptSession, navigate])

  const startOver = useCallback(() => {
    void run(async () => {
      try {
        await cancelSetup()
      } catch (err) {
        // A session that already ended needs no cancel.
        if (!(err instanceof ApiError && err.code === SETUP_ERROR_CODES.session)) {
          throw err
        }
      }
      show({ kind: 'code', sessionEnded: false })
    })
  }, [run, show])

  const reload = useCallback(() => {
    show({ kind: 'loading' })
    void load()
  }, [show, load])

  const signIn = useCallback(() => goToLogin(), [goToLogin])

  return { view, loopback, busy, error, start, account, verify, back, showNewCodes, finish, startOver, reload, signIn }
}
