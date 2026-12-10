import { useState } from 'react'
import { Alert, Box, Button, Typography } from '@mui/material'
import { isOpenRequest } from '../../api/phaseF'
import type { PackageRequest, PackagesSelection } from '../../api/phaseF'
import type { InventoryResult } from '../../api/types'
import { ALLOW_PACKAGES_COMMAND, contentPhaseF } from '../../contentPhaseF'
import {
  usePackagesCreate,
  usePackagesOptions,
  usePackagesPolling,
  usePackagesRequests,
} from '../../hooks/usePhaseF'
import type { PackagesActionOutcome } from '../../hooks/usePhaseF'
import { CopyCommand } from '../dotfiles/CopyCommand'
import { RequestDetail } from './RequestDetail'
import { RequestForm } from './RequestForm'
import { RequestList } from './RequestList'
import { lastCodeAfter, packagesTabView } from './tabView'
import type { PackagesTabView } from './tabView'

interface PackagesTabProps {
  machine: string
  online: boolean
  role: string
  caps: readonly string[]
  inventory: InventoryResult | null
  // onChanged reloads the machine (grants, online state, inventory) after an
  // answer that says its grants, presence or envmgr changed.
  onChanged: () => void
}

// Refusals that hold until the machine accepts a call that disproves them
// (lastCodeAfter): the tab shows their banner.
const LASTING_CODES: ReadonlySet<string> = new Set(['not_granted', 'unknown_operation', 'read_only', 'privileged'])

// Failures after which the machine record may have changed (its grant, its
// role, its presence, its envmgr): reload it.
const RELOAD_CODES: ReadonlySet<string> = new Set(['not_granted', 'offline', 'not_found', 'unknown_operation', 'read_only'])

// PackageFile tells apart no inventory yet, an inventory without a packages
// part (the machine leaves it out when it has no package file or its check
// failed) and the file's presence the machine reported.
function PackageFile({ inventory }: { inventory: InventoryResult | null }) {
  const s = contentPhaseF.summary
  const packages = inventory?.packages ?? null
  const value = inventory === null
    ? s.unknown
    : packages === null
      ? s.notReported
      : packages.packageFileExists === true ? s.present : s.notFound
  return (
    <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', columnGap: 2 }}>
      <Typography variant="body2" color="text.secondary">{s.packageFile}</Typography>
      <Typography variant="body2">{value}</Typography>
    </Box>
  )
}

interface BannerProps {
  view: PackagesTabView
  // The inventory's version, shown when the version rule found it too old.
  version: string | undefined
  // The machine answered that it runs an older envmgr.
  answeredOld: boolean
  openRequest: PackageRequest | null
  held: readonly PackageRequest[]
  onView: (id: string) => void
}

// Banner is the tab's one state banner (tabView decides which).
function Banner({ view, version, answeredOld, openRequest, held, onView }: BannerProps) {
  const b = contentPhaseF.banners
  switch (view.banner) {
    case null:
      return null
    case 'offline':
      return <Alert severity="info">{b.offline}</Alert>
    case 'notGranted':
      return (
        <Alert severity="info">
          {b.notGranted}
          <CopyCommand command={ALLOW_PACKAGES_COMMAND} />
          {view.versionSupport === 'unknown' && (
            <Typography variant="body2" sx={{ mt: 1 }}>{b.notGrantedVersionUnknown}</Typography>
          )}
        </Alert>
      )
    case 'update': {
      // The version is shown only when it parsed as one (the version rule
      // said too old).
      const text = view.versionSupport === 'too_old' && version
        ? b.updateReported(version)
        : answeredOld ? b.updateAnswered : b.update
      return <Alert severity="warning">{text}</Alert>
    }
    case 'readOnly':
      return <Alert severity="info">{b.readOnly}</Alert>
    case 'privileged':
      return <Alert severity="warning">{b.privileged}</Alert>
    case 'requestOpen':
      return (
        <Alert
          severity="info"
          action={openRequest && (
            <Button size="small" color="inherit" onClick={() => onView(openRequest.id)}>{b.viewOpen}</Button>
          )}
        >
          {b.requestOpen}
        </Alert>
      )
    case 'held':
      return (
        <Alert
          severity="info"
          action={held.length > 0 && (
            <Button size="small" color="inherit" onClick={() => onView(held[0].id)}>{b.viewHeld}</Button>
          )}
        >
          {b.held(held.length)}
        </Alert>
      )
  }
}

// PackagesTab is the Packages tab of a machine (admin panel phase F): one
// state banner, the machine's package requests, the details of one, and the
// form that asks the machine for packages. A request only names groups of
// the machine's package file or names of its built-in catalog; the machine
// makes the plan, and nothing is installed until a person there approves it
// in a terminal.
export function PackagesTab({ machine, online, role, caps, inventory, onChanged }: PackagesTabProps) {
  const list = usePackagesRequests(machine)
  const options = usePackagesOptions(machine)
  const create = usePackagesCreate(machine)
  const [lastCode, setLastCode] = useState<string | null>(null)
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [formOpen, setFormOpen] = useState(false)
  const [formKey, setFormKey] = useState(0)

  const openRequest = list.requests.find(isOpenRequest) ?? null
  const held = list.requests.filter((r) => r.state === 'held')
  const version = inventory?.system?.envmgrVersion
  const view = packagesTabView({
    online,
    role,
    granted: caps.includes('packages'),
    version: typeof version === 'string' ? version : undefined,
    lastCode,
    openRequest: openRequest !== null,
    heldCount: held.length,
    listLoaded: list.loaded,
  })
  usePackagesPolling(list.poll, openRequest !== null)

  const settle = (outcome: PackagesActionOutcome | null) => {
    if (outcome === null) {
      return
    }
    if (outcome.ok) {
      setLastCode((code) => lastCodeAfter(code, outcome.from))
      return
    }
    const code = outcome.failure.code
    if (code !== null && LASTING_CODES.has(code)) {
      setLastCode(code)
    }
    if (code !== null && RELOAD_CODES.has(code)) {
      onChanged()
    }
  }

  // After a create, send or cancel, whatever the outcome, the list shows the
  // hub's records again (a new or changed request, an unconfirmed one, or the
  // open request a refusal was about).
  const afterWrite = (outcome: PackagesActionOutcome | null) => {
    settle(outcome)
    if (outcome !== null) {
      void list.refresh()
    }
  }

  const openForm = () => {
    create.reset()
    setFormKey((k) => k + 1)
    setFormOpen(true)
    void options.load().then(settle)
  }

  const submit = (selection: PackagesSelection, totpCode: string) => {
    void create.create(selection, totpCode).then((outcome) => {
      afterWrite(outcome)
      if (outcome !== null && outcome.ok) {
        setFormOpen(false)
        if (outcome.request) {
          setSelectedId(outcome.request.id)
        }
      }
    })
  }

  const selected = selectedId === null ? null : (list.requests.find((r) => r.id === selectedId) ?? null)

  return (
    <Box sx={{ py: 2, display: 'grid', gap: 2 }}>
      <Typography variant="body2" color="text.secondary">{contentPhaseF.intro}</Typography>
      <PackageFile inventory={inventory} />
      <Banner
        view={view}
        version={typeof version === 'string' ? version : undefined}
        answeredOld={lastCode === 'unknown_operation'}
        openRequest={openRequest}
        held={held}
        onView={setSelectedId}
      />
      <Box>
        <Button variant="contained" size="small" disabled={!view.canRequest} onClick={openForm}>
          {contentPhaseF.actions.newRequest}
        </Button>
      </Box>
      <RequestList
        requests={list.requests}
        loaded={list.loaded}
        failure={list.failure}
        selectedId={selectedId}
        onSelect={setSelectedId}
      />
      {selectedId !== null && (
        <RequestDetail
          key={selectedId}
          machine={machine}
          requestId={selectedId}
          listed={selected}
          online={online}
          canSend={view.canSend}
          onOutcome={afterWrite}
          onClose={() => setSelectedId(null)}
        />
      )}
      <RequestForm
        key={formKey}
        open={formOpen}
        machine={machine}
        allowed={view.canRequest}
        options={options}
        create={create}
        onSubmit={submit}
        onReload={() => void options.load().then(settle)}
        onClose={() => setFormOpen(false)}
      />
    </Box>
  )
}
