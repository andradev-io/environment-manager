import { useEffect, useRef, useState } from 'react'
import { Alert, Box, Button, Paper, Typography } from '@mui/material'
import { content } from '../../content'
import { ALLOW_DOTFILES_COMMAND, contentPhaseE, failureText } from '../../contentPhaseE'
import { entriesOf } from '../../api/phaseE'
import type { DotfilesMode } from '../../api/phaseE'
import type { InventoryResult } from '../../api/types'
import {
  useDotfilesPlan,
  useDotfilesPull,
  useDotfilesStatus,
  useDotfilesUnlink,
} from '../../hooks/usePhaseE'
import type { DotfilesOutcome } from '../../hooks/usePhaseE'
import { CopyCommand } from './CopyCommand'
import { LinkPlanDialog } from './LinkPlanDialog'
import { PlanTable } from './PlanTable'
import { PullDialog } from './PullDialog'
import { RepoFacts } from './RepoFacts'
import { UnlinkDialog } from './UnlinkDialog'
import { dotfilesTabView, failureInBanner, nextLastCode } from './tabView'
import type { DotfilesBanner, DotfilesTabView } from './tabView'

interface DotfilesTabProps {
  machine: string
  online: boolean
  role: string
  caps: readonly string[]
  inventory: InventoryResult | null
  // onChanged reloads the machine (grants, online state, inventory) after a
  // change on it or an answer that says its grants or presence changed.
  onChanged: () => void
}

type DialogName = 'pull' | 'plan' | 'unlink' | null

// Failures after which the machine record may have changed (its grant, its
// presence, its envmgr) or the machine may have changed in part: reload it.
// They say nothing about the machine's dotfiles, so they mark nothing shown
// as out of date. A real write whose effect is unknown (a 5xx, no answer,
// git_failed, ...) reloads too and does mark it: its outcome says
// mayHaveChanged.
const RELOAD_CODES: ReadonlySet<string> = new Set([
  'not_granted',
  'offline',
  'not_found',
  'unknown_operation',
  'timeout',
  'stopped',
])

// After something may have changed on the machine the summary shown
// predates it: the machine sends its next inventory only after it answered.
// The tab reloads the machine SUMMARY_RELOADS more times while the
// inventory's collection time has not moved, the first after
// SUMMARY_RELOAD_FIRST_MS and each next one twice as late (45 s in all).
export const SUMMARY_RELOAD_FIRST_MS = 3_000
export const SUMMARY_RELOADS = 4

// SummaryWait is the collection time of the inventory shown when something
// may have changed, and how many follow-up reloads were asked since.
interface SummaryWait {
  collectedAt: string | null
  reloads: number
}

function nonNegative(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : undefined
}

// SummaryStale says whether the summary shown predates a change on the
// machine: no, yes while the tab still reloads the machine for a newer
// inventory, or yes after its last follow-up reload.
type SummaryStale = 'no' | 'waiting' | 'stopped'

// Summary shows the dotfiles part of the last inventory: whether a
// repository is registered, the recorded links, and the repository's git
// state when the machine sent it. stale says whether it predates a change
// there.
function Summary({ inventory, stale }: { inventory: InventoryResult | null; stale: SummaryStale }) {
  const s = contentPhaseE.summary
  if (!inventory) {
    return <Alert severity="info">{s.noInventory}</Alert>
  }
  const notice = stale !== 'no' && (
    <Alert severity="info">{stale === 'waiting' ? s.changedSince : s.changedSinceStopped}</Alert>
  )
  const dotfiles = inventory.dotfiles
  if (!dotfiles) {
    return (
      <Box sx={{ display: 'grid', gap: 1 }}>
        {notice}
        <Typography variant="body2" color="text.secondary">{s.notConfigured}</Typography>
      </Box>
    )
  }
  const detail = dotfiles.detail ?? null
  const extra: [string, string][] = []
  if (detail) {
    // The machine leaves the count out when it did not count the entries
    // (too many of them, or its time ran out): not counted, never 0.
    const notInPlace = nonNegative(detail.notInPlace)
    extra.push([s.notInPlace, notInPlace === undefined ? s.notCounted : String(notInPlace)])
  }
  return (
    <Box sx={{ display: 'grid', gap: 1 }}>
      {notice}
      <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', columnGap: 2, rowGap: 0.5 }}>
        <Typography variant="body2" color="text.secondary">{s.registered}</Typography>
        <Typography variant="body2">{dotfiles.registered ? s.yes : s.no}</Typography>
        <Typography variant="body2" color="text.secondary">{s.linksOk}</Typography>
        <Typography variant="body2">{nonNegative(dotfiles.linksOk) ?? 0}</Typography>
        <Typography variant="body2" color="text.secondary">{s.linksBroken}</Typography>
        <Typography variant="body2">{nonNegative(dotfiles.linksBroken) ?? 0}</Typography>
      </Box>
      {/* A folder that is not a git repository has no git facts to show, whatever fields came with it. */}
      {detail && (detail.notGit === true ? (
        <>
          <Typography variant="body2">{s.notGit}</Typography>
          <RepoFacts repo={{}} extra={extra} />
        </>
      ) : (
        <RepoFacts repo={detail} extra={extra} />
      ))}
    </Box>
  )
}

// Banner is the tab's one state banner.
function Banner({ view, version }: { view: DotfilesTabView; version: string | undefined }) {
  const b = contentPhaseE.banners
  const banner: DotfilesBanner | null = view.banner
  switch (banner) {
    case null:
      return null
    case 'notGranted':
      return (
        <Alert severity="info">
          {b.notGranted}
          <CopyCommand command={ALLOW_DOTFILES_COMMAND} />
          {view.versionSupport === 'unknown' && (
            <Typography variant="body2" sx={{ mt: 1 }}>{b.notGrantedVersionUnknown}</Typography>
          )}
        </Alert>
      )
    case 'update':
      // The version is shown only when it parsed as one (the version rule
      // said too old); otherwise the banner names the minimum only.
      return <Alert severity="warning">{view.versionSupport === 'too_old' && version ? b.updateReported(version) : b.update}</Alert>
    case 'offline':
      return <Alert severity="info">{b.offline}</Alert>
    case 'privileged':
      return <Alert severity="warning">{b.privileged}</Alert>
    case 'noRepository':
      return <Alert severity="info">{b.noRepository}</Alert>
    case 'repoRefused':
      return <Alert severity="warning">{b.repoRefused}</Alert>
    case 'readOnly':
      return <Alert severity="info">{b.readOnly}</Alert>
    case 'busy':
      return <Alert severity="warning">{b.busy}</Alert>
    case 'parentOld':
      return <Alert severity="warning">{b.parentOld}</Alert>
  }
}

// DotfilesTab is the Dotfiles tab of a machine (admin panel phase E): the
// inventory summary, one state banner, and the actions (check status, pull,
// plan and link, unlink) on the machine's registered repository. Nothing on
// this tab can name a path, a URL or an entry: the machine acts only on its
// own registered repository.
export function DotfilesTab({ machine, online, role, caps, inventory, onChanged }: DotfilesTabProps) {
  const status = useDotfilesStatus(machine)
  const pull = useDotfilesPull(machine)
  const plan = useDotfilesPlan(machine)
  const unlink = useDotfilesUnlink(machine)
  const [lastCode, setLastCode] = useState<string | null>(null)
  const [dialog, setDialog] = useState<DialogName>(null)
  const [summaryWait, setSummaryWait] = useState<SummaryWait | null>(null)

  // The summary predates a change on the machine while the inventory shown
  // is the one that was shown when the change happened.
  const collectedAt = typeof inventory?.collectedAt === 'string' ? inventory.collectedAt : null
  const summaryStale: SummaryStale = summaryWait === null || summaryWait.collectedAt !== collectedAt
    ? 'no'
    : summaryWait.reloads < SUMMARY_RELOADS ? 'waiting' : 'stopped'
  // The collection time on screen now, for settle: an action's answer is
  // settled in a closure made when it started, and a reload may have
  // brought another inventory while it ran.
  const shownCollectedAt = useRef(collectedAt)
  useEffect(() => {
    shownCollectedAt.current = collectedAt
  }, [collectedAt])

  useEffect(() => {
    if (summaryWait === null || summaryWait.collectedAt !== collectedAt || summaryWait.reloads >= SUMMARY_RELOADS) {
      return
    }
    const timer = window.setTimeout(() => {
      setSummaryWait((w) => (w === null ? w : { ...w, reloads: w.reloads + 1 }))
      onChanged()
    }, SUMMARY_RELOAD_FIRST_MS * 2 ** summaryWait.reloads)
    return () => window.clearTimeout(timer)
  }, [summaryWait, collectedAt, onChanged])

  const version = inventory?.system?.envmgrVersion
  const registered = status.status !== null
    ? status.status.registered === true
    : inventory ? inventory.dotfiles?.registered === true : undefined
  const view = dotfilesTabView({
    online,
    role,
    granted: caps.includes('dotfiles'),
    version: typeof version === 'string' ? version : undefined,
    registered,
    lastCode,
  })
  const running = status.loading || pull.loading || plan.loading !== null || unlink.loading !== null
  const a = contentPhaseE.actions
  // Local changes from the last status, else from the inventory's detail.
  const dirty = nonNegative(status.status?.repo?.dirty) ?? nonNegative(inventory?.dotfiles?.detail?.dirty) ?? 0
  // Whether the registered folder is not a git repository there: from the
  // last status when it carried the repository, else from the inventory's
  // detail (an older machine never says so, and keeps Pull).
  const statusRepo = status.status?.repo
  const notGit = statusRepo ? statusRepo.git === false : inventory?.dotfiles?.detail?.notGit === true
  const pullHint = notGit ? a.pullNotGitHint : dirty > 0 ? a.pullDirtyHint : null

  const settle = (outcome: DotfilesOutcome | null) => {
    if (outcome === null) {
      return
    }
    setLastCode((prev) => nextLastCode(prev, outcome.ok ? outcome : { ok: false, code: outcome.failure.code }))
    // Something may have changed on the machine: a change, or a real write
    // whose effect is unknown. A refusal or a failed read changed nothing.
    const mayHaveChanged = outcome.ok ? outcome.changed : outcome.mayHaveChanged
    if (mayHaveChanged) {
      status.markStale()
      setSummaryWait({ collectedAt: shownCollectedAt.current, reloads: 0 })
    }
    if (mayHaveChanged || (!outcome.ok && outcome.failure.code !== null && RELOAD_CODES.has(outcome.failure.code))) {
      onChanged()
    }
  }

  const openPlan = (mode: DotfilesMode) => {
    setDialog('plan')
    void plan.load(mode).then(settle)
  }

  const openPull = () => {
    pull.reset()
    setDialog('pull')
  }

  const openUnlink = () => {
    setDialog('unlink')
    void unlink.start().then(settle)
  }

  const closeDialog = () => {
    setDialog(null)
    pull.reset()
    plan.reset()
    unlink.reset()
  }

  const statusEntries = entriesOf(status.status)
  const actionsOff = view.actions === 'disabled' || running

  return (
    <Box sx={{ py: 2, display: 'grid', gap: 2 }}>
      <Summary inventory={inventory} stale={summaryStale} />
      <Banner view={view} version={typeof version === 'string' ? version : undefined} />

      {view.actions !== 'none' && (
        <Box sx={{ display: 'grid', gap: 1 }}>
          <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap' }}>
            <Button variant="outlined" size="small" disabled={actionsOff} onClick={() => void status.check().then(settle)}>
              {status.loading ? content.common.loading : a.checkStatus}
            </Button>
            {(view.actions === 'all' || view.actions === 'disabled') && (
              <>
                <Button variant="outlined" size="small" disabled={actionsOff || pullHint !== null} onClick={openPull}>
                  {a.pull}
                </Button>
                <Button variant="contained" size="small" disabled={actionsOff} onClick={() => openPlan('link')}>
                  {a.showPlan}
                </Button>
                <Button variant="outlined" size="small" color="error" disabled={actionsOff} onClick={openUnlink}>
                  {a.unlink}
                </Button>
              </>
            )}
          </Box>
          {pullHint !== null && (view.actions === 'all' || view.actions === 'disabled') && (
            <Typography variant="caption" color="text.secondary">{pullHint}</Typography>
          )}
        </Box>
      )}

      {/* A failure the banner already says (busy, locked, offline, a lasting refusal) is said once, there. */}
      {status.failure && !failureInBanner(view, status.failure.code) && (
        <Alert severity="error">{failureText(status.failure)}</Alert>
      )}

      {status.status !== null && (
        <Paper variant="outlined" sx={{ p: 2, display: 'grid', gap: 1.5 }}>
          <Typography variant="subtitle2">{contentPhaseE.status.title}</Typography>
          {status.stale && <Alert severity="info">{contentPhaseE.status.changedSince}</Alert>}
          {status.status.registered !== true ? (
            <Typography variant="body2">{contentPhaseE.status.notRegistered}</Typography>
          ) : (
            <>
              {status.status.repo && (status.status.repo.git === false
                ? <Typography variant="body2">{contentPhaseE.summary.notGit}</Typography>
                : <RepoFacts repo={status.status.repo} />)}
              {status.status.counts && (
                <Typography variant="body2">
                  {contentPhaseE.status.counts(
                    status.status.counts.total ?? statusEntries.length,
                    status.status.counts.inPlace ?? 0,
                    status.status.counts.notInPlace ?? 0,
                  )}
                </Typography>
              )}
              {statusEntries.length > 0
                ? <PlanTable entries={statusEntries} kind="status" />
                : <Typography variant="body2" color="text.secondary">{contentPhaseE.status.noEntries}</Typography>}
            </>
          )}
        </Paper>
      )}

      <PullDialog
        open={dialog === 'pull'}
        machine={machine}
        flow={pull}
        onPull={() => void pull.pull().then(settle)}
        onShowPlan={() => {
          pull.reset()
          openPlan('link')
        }}
        onClose={closeDialog}
      />
      <LinkPlanDialog
        open={dialog === 'plan'}
        machine={machine}
        windows={inventory?.system?.os === 'windows'}
        flow={plan}
        onMode={(mode) => void plan.load(mode).then(settle)}
        onLink={(code) => void plan.link(code).then(settle)}
        onReload={() => void plan.load(plan.mode).then(settle)}
        onClose={closeDialog}
      />
      <UnlinkDialog
        open={dialog === 'unlink'}
        machine={machine}
        flow={unlink}
        onConfirm={() => void unlink.confirm().then(settle)}
        onReload={() => void unlink.start().then(settle)}
        onClose={closeDialog}
      />
    </Box>
  )
}
