import { Fragment, useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Chip,
  Link,
  Paper,
  Tab,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  Tabs,
  TextField,
  Typography,
} from '@mui/material'
import { Link as RouterLink, useNavigate, useParams } from 'react-router-dom'
import { content } from '../content'
import { useMachine, useHostsWrite } from '../hooks/useMachines'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { RemoveGrantDialog } from '../components/common/RemoveGrantDialog'
import { DotfilesTab } from '../components/dotfiles/DotfilesTab'
import { PackagesTab } from '../components/packages/PackagesTab'
import { contentPhaseF, packagesRemovalText } from '../contentPhaseF'
import type { GrantRemoval } from '../contentPhaseF'
import {
  applyProfileHosts,
  hostsAdd,
  hostsRemove,
  hostsSetGroupEnabled,
  hostsUnapply,
} from '../api/client'
import type { HostsResult, InventoryHostsGroup, InventoryProfile, InventoryResult, MachineSystem } from '../api/types'
import { statusColors } from '../theme'
import { contentConfig } from '../contentConfig'
import { SourceBadge } from '../components/config/SourceBadge'
import { MachineSourceAttach } from '../components/config/MachineSourceAttach'

function SystemTab({ system }: { system: MachineSystem }) {
  // Only Linux reports a distro; Windows and macOS leave both fields out.
  const distro = [system.distroId, system.distroVersion].filter(Boolean).join(' ')
  const entries: [string, string][] = [
    ['OS', system.os],
    ['Architecture', system.arch],
    ...(system.distroId ? [['Distro', distro] as [string, string]] : []),
    ['Hostname', system.hostname],
    ['envmgr Version', system.envmgrVersion],
  ]

  return (
    <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', gap: 1, py: 2 }}>
      {entries.map(([label, value]) => (
        <Fragment key={label}>
          <Typography variant="body2" color="text.secondary">{label}</Typography>
          <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{value}</Typography>
        </Fragment>
      ))}
    </Box>
  )
}

// ProfilesTab lists the machine's profiles from its inventory. The arrays
// come from the child as uploaded, so a null list is read as empty. A
// profile's config-server source shows as a badge (phase G); a profile with
// secret references stays locked whatever its source.
function ProfilesTab({ machine, profiles }: { machine: string; profiles: InventoryProfile[] }) {
  if (profiles.length === 0) {
    return <EmptyState message={content.machineDetail.noProfiles} />
  }
  return (
    <Table size="small">
      <TableHead>
        <TableRow>
          <TableCell>Name</TableCell>
          <TableCell>Variables</TableCell>
          <TableCell>Hosts</TableCell>
          <TableCell>Remote</TableCell>
          <TableCell>Refs</TableCell>
          <TableCell>{contentConfig.columns.columnSource}</TableCell>
        </TableRow>
      </TableHead>
      <TableBody>
        {profiles.map((p) => (
          <TableRow key={p.name}>
            {/* A link, not a clickable row: the keyboard and screen readers
                reach it, and it opens in a new tab too. */}
            <TableCell>
              <Link component={RouterLink} to={`/profiles/${encodeURIComponent(p.name)}?machine=${encodeURIComponent(machine)}`}>
                {p.name}
              </Link>
            </TableCell>
            <TableCell>{(p.varNames ?? []).length}</TableCell>
            <TableCell>{p.hostsEntryCount}</TableCell>
            <TableCell>{p.remoteWritten ? '✓' : ''}</TableCell>
            <TableCell>{p.hasReferences ? '🔒' : ''}</TableCell>
            <TableCell>
              <SourceBadge config={p.config} configInvalid={p.configInvalid} />
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

// HostsResultView shows the child's answer for a hosts write: diff, backup
// and warning metadata only (never profile values).
function HostsResultView({ result }: { result: HostsResult }) {
  return (
    <Paper variant="outlined" sx={{ p: 2, mt: 2, bgcolor: 'background.default' }}>
      <Typography variant="body2" color="text.secondary" gutterBottom>{content.hosts.diffTitle}</Typography>
      {result.warning && <Alert severity="warning" sx={{ mb: 1 }}>{result.warning}</Alert>}
      {result.diff ? (
        <Typography component="pre" sx={{ fontFamily: '"JetBrains Mono", monospace', fontSize: '0.8rem', whiteSpace: 'pre-wrap', m: 0 }}>
          {result.diff}
        </Typography>
      ) : (
        <Typography variant="body2">{result.changed ? 'Changed' : 'No changes'}</Typography>
      )}
      {result.backup && <Typography variant="caption" color="text.secondary">Backup: {result.backup}</Typography>}
    </Paper>
  )
}

// HostsTab: the hosts write forms (phase C3). Disabled entirely when the
// machine's caps lack 'hosts' (grant refusal would answer 403 anyway).
// onChanged reads the machine again after every real write; role and caps
// are the machine's, for the steps that grant hosts.
function HostsTab({ machine, role, caps, onChanged }: { machine: string; role: string; caps: readonly string[]; onChanged: () => void }) {
  const [applyProfile, setApplyProfile] = useState('')
  const [totp, setTotp] = useState('')
  const [ip, setIp] = useState('')
  const [hostnames, setHostnames] = useState('')
  const [group, setGroup] = useState('')
  const [removeHostname, setRemoveHostname] = useState('')
  const [removeGroup, setRemoveGroup] = useState('')
  const [toggleGroup, setToggleGroup] = useState('')
  const { loading: busy, error, result, run } = useHostsWrite()

  if (!caps.includes('hosts')) {
    return <Alert severity="info">{content.hosts.notGranted(machine, role, caps)}</Alert>
  }

  // write runs a real hosts write and then reads the machine again, so its
  // hosts summary follows. A failed write too: one that timed out may still
  // have landed. Dry runs change nothing and use run alone.
  const write = (call: () => Promise<{ ok: boolean; hosts?: HostsResult }>) => {
    void run(call).then(onChanged)
  }

  // withTotp runs a real apply or unapply with the typed code and clears the
  // field at once: the hub claims the code's time step before any work, so
  // the code is spent whatever the answer (dry runs take no code).
  const withTotp = (call: (code: string) => Promise<{ ok: boolean; hosts?: HostsResult }>) => {
    const code = totp
    setTotp('')
    write(() => call(code))
  }

  return (
    <Box sx={{ py: 2, display: 'grid', gap: 3 }}>
      {error && <Alert severity="error">{error}</Alert>}
      {result && <HostsResultView result={result} />}

      <Box>
        <Typography variant="subtitle2" gutterBottom>{content.hosts.applyProfileLabel}</Typography>
        <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
          <TextField size="small" label="Profile" value={applyProfile} onChange={(e) => setApplyProfile(e.target.value)} disabled={busy} />
          <TextField size="small" label={content.reveal.totpLabel} inputMode="numeric" value={totp}
            onChange={(e) => setTotp(e.target.value.replace(/\D/g, '').slice(0, 6))} disabled={busy} sx={{ maxWidth: 140 }} />
          <Button size="small" variant="outlined" disabled={busy || !applyProfile}
            aria-label={content.hosts.dryRunApplyLabel}
            onClick={() => void run(() => applyProfileHosts(applyProfile, machine, '', true))}>
            {content.hosts.dryRunButton}
          </Button>
          <Button size="small" variant="contained" disabled={busy || !applyProfile || totp.length !== 6}
            onClick={() => withTotp((code) => applyProfileHosts(applyProfile, machine, code, false))}>
            {content.hosts.applyProfileLabel}
          </Button>
        </Box>
        <Box sx={{ mt: 1 }}>
          <Button size="small" variant="outlined" disabled={busy || totp.length !== 6}
            onClick={() => withTotp((code) => hostsUnapply(machine, code, false))}>
            {content.hosts.unapplyButton}
          </Button>
          <Button size="small" disabled={busy}
            aria-label={content.hosts.dryRunUnapplyLabel}
            onClick={() => void run(() => hostsUnapply(machine, '', true))}>
            {content.hosts.dryRunButton}
          </Button>
        </Box>
      </Box>

      <Box>
        <Typography variant="subtitle2" gutterBottom>{content.hosts.addEntryButton}</Typography>
        <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
          <TextField size="small" label={content.hosts.ipLabel} value={ip} onChange={(e) => setIp(e.target.value)} disabled={busy} />
          <TextField size="small" label={content.hosts.hostnamesLabel} value={hostnames} onChange={(e) => setHostnames(e.target.value)} disabled={busy} />
          <TextField size="small" label={content.hosts.groupLabel} value={group} onChange={(e) => setGroup(e.target.value)} disabled={busy}
            slotProps={{ htmlInput: { 'aria-label': content.hosts.addGroupLabel } }} />
          <Button size="small" variant="contained" disabled={busy || !ip || !hostnames.trim()}
            onClick={() => write(() => hostsAdd(machine, { ip, hostnames: hostnames.trim().split(/\s+/), group: group || undefined }))}>
            {content.hosts.addEntryButton}
          </Button>
        </Box>
      </Box>

      <Box>
        <Typography variant="subtitle2" gutterBottom>{content.hosts.removeEntryButton}</Typography>
        <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
          <TextField size="small" label={content.hosts.hostnameLabel} value={removeHostname} onChange={(e) => setRemoveHostname(e.target.value)} disabled={busy} />
          <TextField size="small" label={content.hosts.groupLabel} value={removeGroup} onChange={(e) => setRemoveGroup(e.target.value)} disabled={busy}
            slotProps={{ htmlInput: { 'aria-label': content.hosts.removeGroupLabel } }} />
          <Button size="small" variant="contained" disabled={busy || !removeHostname}
            onClick={() => write(() => hostsRemove(machine, removeHostname, removeGroup, false))}>
            {content.hosts.removeEntryButton}
          </Button>
        </Box>
      </Box>

      <Box>
        <Typography variant="subtitle2" gutterBottom>{content.hosts.enableButton} / {content.hosts.disableButton}</Typography>
        <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
          <TextField size="small" label={content.hosts.groupLabel} value={toggleGroup} onChange={(e) => setToggleGroup(e.target.value)} disabled={busy}
            slotProps={{ htmlInput: { 'aria-label': content.hosts.toggleGroupLabel } }} />
          <Button size="small" variant="contained" disabled={busy || !toggleGroup}
            onClick={() => write(() => hostsSetGroupEnabled(machine, toggleGroup, true, false))}>
            {content.hosts.enableButton}
          </Button>
          <Button size="small" variant="outlined" disabled={busy || !toggleGroup}
            onClick={() => write(() => hostsSetGroupEnabled(machine, toggleGroup, false, false))}>
            {content.hosts.disableButton}
          </Button>
        </Box>
      </Box>
    </Box>
  )
}

const mono = { fontFamily: '"JetBrains Mono", monospace', fontSize: '0.8rem' }

// HostsGroupTable shows one group of the managed hosts block: its name, an
// Enabled/Disabled chip and its entries. Every value is React text (the hub
// checked them with the hosts rules; nothing is rendered as HTML).
function HostsGroupTable({ group }: { group: InventoryHostsGroup }) {
  const entries = group.entries ?? []
  const label = content.machineDetail.hostsGroupLabel(group.name)
  return (
    <Paper variant="outlined" sx={{ p: 2, bgcolor: 'background.default' }}>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, mb: 1 }}>
        <Typography variant="subtitle2" component="h3" sx={mono}>{group.name}</Typography>
        <Chip
          size="small"
          label={group.enabled ? content.machineDetail.hostsGroupEnabled : content.machineDetail.hostsGroupDisabled}
          color={group.enabled ? 'success' : 'default'}
          variant={group.enabled ? 'filled' : 'outlined'}
        />
      </Box>
      {entries.length === 0 ? (
        <Typography variant="body2" color="text.secondary">{content.machineDetail.hostsGroupNoEntries}</Typography>
      ) : (
        <Table size="small" aria-label={label}>
          <TableHead>
            <TableRow>
              <TableCell>{content.machineDetail.hostsIpColumn}</TableCell>
              <TableCell>{content.machineDetail.hostsHostnamesColumn}</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {entries.map((e, i) => (
              // The same address may appear on two lines of a group: the
              // position keeps the keys apart.
              <TableRow key={`${i}-${e.ip}`}>
                <TableCell sx={mono}>{e.ip}</TableCell>
                <TableCell sx={mono}>{(e.hostnames ?? []).join(' ')}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Paper>
  )
}

// HostsSummary shows the hosts part of the inventory, when there is one: the
// applied profile, then the managed block's groups and entries when the
// machine reports them (only with the hosts grant), or their count.
function HostsSummary({ inventory }: { inventory: InventoryResult | null }) {
  if (!inventory) {
    return <Alert severity="info" sx={{ mb: 2 }}>{content.machineDetail.noInventory}</Alert>
  }
  const hosts = inventory.hosts
  if (!hosts) {
    return <EmptyState message={content.machineDetail.notConfigured} />
  }
  const groups = hosts.groups ?? []
  return (
    <Box sx={{ mb: 2 }}>
      {hosts.appliedProfile && (
        <Chip label={content.machineDetail.appliedProfile(hosts.appliedProfile)} size="small" color="primary" sx={{ mb: 1 }} />
      )}
      {groups.length > 0 ? (
        <Box sx={{ display: 'grid', gap: 2 }}>
          {hosts.truncated && <Alert severity="warning">{content.machineDetail.hostsTruncated}</Alert>}
          {groups.map((g) => <HostsGroupTable key={g.name} group={g} />)}
        </Box>
      ) : (
        <Paper variant="outlined" sx={{ p: 2, bgcolor: 'background.default' }}>
          <Typography variant="body2" sx={mono}>
            {hosts.hasManagedBlock ? content.machineDetail.hostsNoEntries(hosts.groupCount) : content.machineDetail.hostsEmptyBlock}
          </Typography>
        </Paper>
      )}
    </Box>
  )
}

// The grants the panel can remove (the hub's removableCaps). Dotfiles
// control, package requests and config-server sources are allowed by the
// person at the machine (`envmgr agent allow dotfiles|packages|config`); the
// panel can take them away, never give them.
const REMOVABLE_CAPS: readonly string[] = ['hosts', 'inventory', 'dotfiles', 'packages', 'config']

// GrantsTab: a Remove grant action per granted cap (phase C7, remove-only).
function GrantsTab({ machine, role, caps, onChanged }: { machine: string; role: string; caps: readonly string[]; onChanged: () => void }) {
  const [dialogCap, setDialogCap] = useState<string | null>(null)
  // The hub's answer to the last packages grant removal: whether the open
  // request was cancelled, is running, or was not reached.
  const [packagesRemoval, setPackagesRemoval] = useState<GrantRemoval | null>(null)
  const removable = caps.filter((c) => REMOVABLE_CAPS.includes(c))
  return (
    <Box sx={{ py: 2 }}>
      {packagesRemoval && (
        <Alert
          severity={packagesRemoval.warn ? 'warning' : 'success'}
          sx={{ mb: 2 }}
          action={<Button color="inherit" size="small" onClick={() => setPackagesRemoval(null)}>{contentPhaseF.grants.dismiss}</Button>}
        >
          {packagesRemoval.lines.map((line) => (
            <Typography key={line} variant="body2">{line}</Typography>
          ))}
        </Alert>
      )}
      {removable.length === 0 ? (
        <EmptyState message={content.machineDetail.noRemovableGrants} />
      ) : (
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>Grant</TableCell>
              <TableCell />
            </TableRow>
          </TableHead>
          <TableBody>
            {removable.map((cap) => (
              <TableRow key={cap}>
                <TableCell>{cap}</TableCell>
                <TableCell align="right">
                  <Button
                    size="small"
                    color="error"
                    variant="outlined"
                    aria-label={content.grants.removeLabel(cap)}
                    onClick={() => setDialogCap(cap)}
                  >
                    {content.grants.removeButton}
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {removable.includes('packages') && (
        <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mt: 1 }}>
          {contentPhaseF.grants.packagesNote}
        </Typography>
      )}
      <RemoveGrantDialog
        open={dialogCap !== null}
        machine={machine}
        cap={dialogCap ?? ''}
        role={role}
        caps={caps}
        onClose={() => setDialogCap(null)}
        onRemoved={(answer) => {
          if (dialogCap === 'packages') {
            setPackagesRemoval(packagesRemovalText(answer))
          }
          onChanged()
        }}
      />
    </Box>
  )
}

function NoInventory() {
  return <Alert severity="info" sx={{ my: 2 }}>{content.machineDetail.noInventory}</Alert>
}

export function MachineDetail() {
  const { name } = useParams<{ name: string }>()
  const navigate = useNavigate()
  const { machine, loading, error, refresh } = useMachine(name || '')
  const [tab, setTab] = useState(0)

  if (loading) return <LoadingState />
  // Only a first read that failed replaces the page. A later read that failed
  // (a reload after a write, or one of the Dotfiles tab's follow-ups) keeps
  // the machine as last read and the open tab with its dialogs, and says so.
  if (!machine) return error ? <ErrorState message={error} onRetry={refresh} /> : <EmptyState message="Machine not found" />

  // Both may be missing: caps from an older hub when the machine holds no
  // grant, the inventory until the machine uploads one (or without the
  // inventory grant). Hosts, Dotfiles, Packages and Grants work without an
  // inventory.
  const caps = machine.caps ?? []
  const inventory = machine.inventory ?? null

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Button size="small" onClick={() => navigate('/machines')}>{content.common.back}</Button>
        <Typography variant="h4">{machine.name}</Typography>
        <Box sx={{ display: 'flex', alignItems: 'center', gap: 0.5 }}>
          <Box
            sx={{
              width: 8,
              height: 8,
              borderRadius: '50%',
              bgcolor: machine.online ? statusColors.online : statusColors.offline,
            }}
          />
          <Typography variant="caption" color="text.secondary">
            {machine.online ? content.machines.statusOnline : content.machines.statusOffline}
          </Typography>
        </Box>
      </Box>

      {error && (
        <Alert
          severity="warning"
          sx={{ mb: 2 }}
          action={<Button color="inherit" size="small" onClick={refresh}>{content.common.retry}</Button>}
        >
          {content.machineDetail.reloadFailed(error)}
        </Alert>
      )}

      <Tabs value={tab} onChange={(_, v: number) => setTab(v)} sx={{ mb: 2 }}>
        <Tab label={content.machineDetail.tabSystem} />
        <Tab label={content.machineDetail.tabProfiles} />
        <Tab label={content.machineDetail.tabHosts} />
        <Tab label={content.machineDetail.tabDotfiles} />
        <Tab label={content.machineDetail.tabPackages} />
        <Tab label={content.machineDetail.tabGrants} />
      </Tabs>

      {tab === 0 && (inventory ? <SystemTab system={inventory.system} /> : <NoInventory />)}

      {tab === 1 && (
        <Box>
          {inventory ? <ProfilesTab machine={machine.name} profiles={inventory.profiles ?? []} /> : <NoInventory />}
          <MachineSourceAttach
            key={machine.name}
            machine={machine.name}
            machineState={machine}
            version={inventory?.system?.envmgrVersion}
            onChanged={refresh}
          />
        </Box>
      )}

      {tab === 2 && (
        <Box>
          <HostsSummary inventory={inventory} />
          <HostsTab machine={machine.name} role={machine.role} caps={caps} onChanged={refresh} />
        </Box>
      )}

      {/* Keyed by machine: another machine's page starts with a clean tab. */}
      {tab === 3 && (
        <DotfilesTab
          key={machine.name}
          machine={machine.name}
          online={machine.online}
          role={machine.role}
          caps={caps}
          inventory={inventory}
          onChanged={refresh}
        />
      )}

      {tab === 4 && (
        <PackagesTab
          key={machine.name}
          machine={machine.name}
          online={machine.online}
          role={machine.role}
          caps={caps}
          inventory={inventory}
          onChanged={refresh}
        />
      )}

      {tab === 5 && <GrantsTab key={machine.name} machine={machine.name} role={machine.role} caps={caps} onChanged={refresh} />}
    </Box>
  )
}
