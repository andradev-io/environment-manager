import { Fragment, useState } from 'react'
import type { ReactNode } from 'react'
import { Alert, Box, Button, Paper, Typography } from '@mui/material'
import { contentConfig } from '../../contentConfig'
import type { ConfigFailure } from '../../api/phaseG'
import type { InventoryConfig, Machine } from '../../api/types'
import { AttachSourceDialog } from './AttachSourceDialog'
import { DetachSourceDialog } from './DetachSourceDialog'
import { useLastRefusal } from './useLastRefusal'
import { attachNotice, detachNotice, sourceView } from './sourceView'
import type { SourceBanner } from './sourceView'

const mono = { fontFamily: '"JetBrains Mono", monospace', wordBreak: 'break-all' } as const

// formatTime shows a time the machine reported (the hub checked its range).
function formatTime(time: string | undefined): string | null {
  if (!time) {
    return null
  }
  const date = new Date(time)
  return Number.isNaN(date.getTime()) ? time : date.toLocaleString()
}

const BANNER_SEVERITY: Record<SourceBanner, 'info' | 'warning'> = {
  machineUnknown: 'warning',
  offline: 'info',
  update: 'warning',
  notAllowed: 'info',
  readOnly: 'info',
  locked: 'warning',
}

interface SourceCardProps {
  profile: string
  machine: string
  config?: InventoryConfig | null
  configInvalid?: boolean
  locked: boolean
  // The machine as the hub lists it: undefined while it loads (nothing is
  // offered yet), null when it could not be read.
  machineState: Pick<Machine, 'online' | 'role' | 'caps' | 'system'> | null | undefined
  // onChanged hears what a successful attach or detach said; the page shows
  // it and reads the profile again.
  onChanged: (notice: string[]) => void
}

type OpenDialog = 'attach' | 'detach' | null

// SourceCard shows one machine's config-server source of a profile: where
// it points, who set it, the key and acceptance state and the last fetch as
// the machine reported them, with Attach / Change source and Detach when the
// machine allows them (one banner says why not otherwise).
export function SourceCard({ profile, machine, config, configInvalid, locked, machineState, onChanged }: SourceCardProps) {
  const [dialog, setDialog] = useState<OpenDialog>(null)
  const refusal = useLastRefusal({ machine: machineState ?? null, locked })
  const t = contentConfig.card
  const view = machineState === undefined ? null : sourceView({ machine: machineState, locked, lastCode: refusal.lastCode })
  const actions = view?.actions === true

  const noteFailure = (failure: ConfigFailure) => refusal.noteFailure(failure.code)
  const succeeded = (notice: string[]) => {
    refusal.clear()
    onChanged(notice)
  }

  return (
    <Paper variant="outlined" sx={{ p: 2, mb: 2, bgcolor: 'background.default' }}>
      <Typography variant="subtitle2" component="h3" gutterBottom>{t.title}</Typography>
      {view?.banner && (
        // A standing state, not news: a note, not a live alert.
        <Alert severity={BANNER_SEVERITY[view.banner]} role="note" sx={{ mb: 1 }}>
          {contentConfig.banners[view.banner]}
        </Alert>
      )}
      <SourceBody profile={profile} config={config} configInvalid={configInvalid} />
      {actions && (
        <Box sx={{ display: 'flex', gap: 1, mt: 1.5, flexWrap: 'wrap' }}>
          {!configInvalid && (
            <Button
              size="small"
              variant="outlined"
              aria-label={config ? t.changeLabel(machine) : t.attachLabel(machine)}
              onClick={() => setDialog('attach')}
            >
              {config ? t.changeButton : t.attachButton}
            </Button>
          )}
          {(config || configInvalid) && (
            <Button size="small" variant="outlined" color="error" aria-label={t.detachLabel(machine)} onClick={() => setDialog('detach')}>
              {t.detachButton}
            </Button>
          )}
        </Box>
      )}
      {dialog === 'attach' && view && (
        <AttachSourceDialog
          machine={machine}
          profile={profile}
          prefill={config ? currentSource(config) : undefined}
          versionSupport={view.versionSupport}
          onClose={() => setDialog(null)}
          onAttached={(name, answer) => succeeded(attachNotice(name, machine, answer))}
          onFailed={noteFailure}
        />
      )}
      {dialog === 'detach' && view && (
        <DetachSourceDialog
          machine={machine}
          profile={profile}
          versionSupport={view.versionSupport}
          onClose={() => setDialog(null)}
          onDetached={(answer) => succeeded(detachNotice(profile, machine, answer))}
          onFailed={noteFailure}
        />
      )}
    </Paper>
  )
}

// currentSource is what Change source starts with: nothing of a source whose
// server is hidden, but still a change, so no saved server is chosen for it.
function currentSource(config: InventoryConfig): { server: string; app: string; env: string } {
  return config.serverHidden ? { server: '', app: '', env: '' } : { server: config.server, app: config.app, env: config.env }
}

// SourceBody is the card's text: nothing but the invalid line for a block
// the hub dropped, "No config-server source" without one, else its rows.
function SourceBody({ profile, config, configInvalid }: { profile: string; config?: InventoryConfig | null; configInvalid?: boolean }) {
  const t = contentConfig.card
  if (configInvalid) {
    return <Typography variant="body2" color="warning.main">{t.invalid}</Typography>
  }
  if (!config) {
    return <Typography variant="body2" color="text.secondary">{t.noSource}</Typography>
  }
  return <SourceRows profile={profile} config={config} />
}

function SourceRows({ profile, config }: { profile: string; config: InventoryConfig }) {
  const t = contentConfig.card
  const parent = config.setBy === 'parent'
  // A parent-set source whose machine holds no key for exactly it reports
  // no cache or status fields at all.
  const notReported = parent && config.keyState === 'missing'
  const lastOk = formatTime(config.lastOkAt)
  const cached = formatTime(config.cachedAt)
  const rows: [string, ReactNode][] = [
    [t.rowServer, config.serverHidden || config.server === '' ? t.serverHidden(profile) : <Box component="span" sx={mono}>{config.server}</Box>],
    [t.rowAppEnv, <Box component="span" sx={mono}>{config.app} / {config.env}</Box>],
    [t.rowSetBy, parent ? t.setByParent : t.setByLocal],
    [t.rowKey, t.keyState(profile, config)],
    ...(parent ? [[t.rowAccept, config.needsAccept ? t.needsAccept(profile) : t.accepted] as [string, ReactNode]] : []),
    [t.rowLastFetch, notReported ? t.notReported : lastOk ? t.lastOk(lastOk) : t.never],
    [t.rowCached, notReported ? t.notReported : cached ?? t.none],
  ]
  if (notReported) {
    rows.push([t.rowLastError, t.notReported])
  } else if (config.lastError) {
    rows.push([t.rowLastError, t.lastError(t.fetchError(config.lastError), formatTime(config.lastErrorAt))])
  }
  return (
    <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', columnGap: 2, rowGap: 0.75 }}>
      {rows.map(([label, value]) => (
        <Fragment key={label}>
          <Typography variant="body2" color="text.secondary">{label}</Typography>
          <Typography variant="body2" component="div">{value}</Typography>
        </Fragment>
      ))}
    </Box>
  )
}
