import { Fragment, useState } from 'react'
import {
 Alert,
 Box,
 Button,
 Chip,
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
import { useNavigate, useParams } from 'react-router-dom'
import { content } from '../content'
import { useMachine, useHostsWrite } from '../hooks/useMachines'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { RemoveGrantDialog } from '../components/common/RemoveGrantDialog'
import {
 applyProfileHosts,
 hostsAdd,
 hostsRemove,
 hostsSetGroupEnabled,
 hostsUnapply,
} from '../api/client'
import type { HostsResult } from '../api/types'
import { statusColors } from '../theme'

function SystemTab({ system }: { system: NonNullable<NonNullable<ReturnType<typeof useMachine>['machine']>['inventory']>['system'] }) {
 const entries = [
 ['OS', system.os],
 ['Architecture', system.arch],
 ['Distro', `${system.distroId} ${system.distroVersion}`],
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
function HostsTab({ machine, hostsGranted }: { machine: string; hostsGranted: boolean }) {
 const [applyProfile, setApplyProfile] = useState('')
 const [totp, setTotp] = useState('')
 const [ip, setIp] = useState('')
 const [hostnames, setHostnames] = useState('')
 const [group, setGroup] = useState('')
 const [removeHostname, setRemoveHostname] = useState('')
 const [removeGroup, setRemoveGroup] = useState('')
 const [toggleGroup, setToggleGroup] = useState('')
 const { loading: busy, error, result, run } = useHostsWrite()

 if (!hostsGranted) {
 return <Alert severity="info">{content.hosts.notGranted}</Alert>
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
 onClick={() => run(() => applyProfileHosts(applyProfile, machine, totp, true))}>
 {content.hosts.dryRunButton}
 </Button>
 <Button size="small" variant="contained" disabled={busy || !applyProfile || totp.length !== 6}
 onClick={() => run(() => applyProfileHosts(applyProfile, machine, totp, false))}>
 {content.hosts.applyProfileLabel}
 </Button>
 </Box>
 <Box sx={{ mt: 1 }}>
 <Button size="small" variant="outlined" disabled={busy || totp.length !== 6}
 onClick={() => run(() => hostsUnapply(machine, totp, false))}>
 {content.hosts.unapplyButton}
 </Button>
 <Button size="small" disabled={busy}
 onClick={() => run(() => hostsUnapply(machine, '', true))}>
 {content.hosts.dryRunButton}
 </Button>
 </Box>
 </Box>

 <Box>
 <Typography variant="subtitle2" gutterBottom>{content.hosts.addEntryButton}</Typography>
 <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
 <TextField size="small" label={content.hosts.ipLabel} value={ip} onChange={(e) => setIp(e.target.value)} disabled={busy} />
 <TextField size="small" label={content.hosts.hostnamesLabel} value={hostnames} onChange={(e) => setHostnames(e.target.value)} disabled={busy} />
 <TextField size="small" label={content.hosts.groupLabel} value={group} onChange={(e) => setGroup(e.target.value)} disabled={busy} />
 <Button size="small" variant="contained" disabled={busy || !ip || !hostnames}
 onClick={() => run(() => hostsAdd(machine, { ip, hostnames: hostnames.split(/\s+/), group: group || undefined }))}>
 {content.hosts.addEntryButton}
 </Button>
 </Box>
 </Box>

 <Box>
 <Typography variant="subtitle2" gutterBottom>{content.hosts.removeEntryButton}</Typography>
 <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
 <TextField size="small" label={content.hosts.hostnameLabel} value={removeHostname} onChange={(e) => setRemoveHostname(e.target.value)} disabled={busy} />
 <TextField size="small" label={content.hosts.groupLabel} value={removeGroup} onChange={(e) => setRemoveGroup(e.target.value)} disabled={busy} />
 <Button size="small" variant="contained" disabled={busy || !removeHostname}
 onClick={() => run(() => hostsRemove(machine, removeHostname, removeGroup, false))}>
 {content.hosts.removeEntryButton}
 </Button>
 </Box>
 </Box>

 <Box>
 <Typography variant="subtitle2" gutterBottom>{content.hosts.enableButton} / {content.hosts.disableButton}</Typography>
 <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', alignItems: 'center' }}>
 <TextField size="small" label={content.hosts.groupLabel} value={toggleGroup} onChange={(e) => setToggleGroup(e.target.value)} disabled={busy} />
 <Button size="small" variant="contained" disabled={busy || !toggleGroup}
 onClick={() => run(() => hostsSetGroupEnabled(machine, toggleGroup, true, false))}>
 {content.hosts.enableButton}
 </Button>
 <Button size="small" variant="outlined" disabled={busy || !toggleGroup}
 onClick={() => run(() => hostsSetGroupEnabled(machine, toggleGroup, false, false))}>
 {content.hosts.disableButton}
 </Button>
 </Box>
 </Box>
 </Box>
 )
}

// GrantsTab: a Remove grant action per granted cap (phase C7, remove-only).
function GrantsTab({ machine, caps, onChanged }: { machine: string; caps: string[]; onChanged: () => void }) {
 const [dialogCap, setDialogCap] = useState<string | null>(null)
 const removable = caps.filter((c) => c === 'hosts' || c === 'inventory')
 return (
 <Box sx={{ py: 2 }}>
 {removable.length === 0 ? (
 <EmptyState message="No removable grants on this machine" />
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
 <Button size="small" color="error" variant="outlined" onClick={() => setDialogCap(cap)}>
 {content.grants.removeButton}
 </Button>
 </TableCell>
 </TableRow>
 ))}
 </TableBody>
 </Table>
 )}
 <RemoveGrantDialog
 open={dialogCap !== null}
 machine={machine}
 cap={dialogCap ?? ''}
 onClose={() => setDialogCap(null)}
 onRemoved={onChanged}
 />
 </Box>
 )
}

export function MachineDetail() {
 const { name } = useParams<{ name: string }>()
 const navigate = useNavigate()
 const { machine, loading, error, refresh } = useMachine(name || '')
 const [tab, setTab] = useState(0)

 if (loading) return <LoadingState />
 if (error) return <ErrorState message={error} onRetry={refresh} />
 if (!machine) return <EmptyState message="Machine not found" />

 const inventory = machine.inventory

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

 {!inventory ? (
 <Alert severity="info">{content.machineDetail.noInventory}</Alert>
 ) : (
 <>
 <Tabs value={tab} onChange={(_, v) => setTab(v)} sx={{ mb: 2 }}>
 <Tab label={content.machineDetail.tabSystem} />
 <Tab label={content.machineDetail.tabProfiles} />
 <Tab label={content.machineDetail.tabHosts} />
 <Tab label={content.machineDetail.tabDotfiles} />
 <Tab label={content.machineDetail.tabPackages} />
 <Tab label="Grants" />
 </Tabs>

 {tab === 0 && <SystemTab system={inventory.system} />}

 {tab === 1 && (
 <Table size="small">
 <TableHead>
 <TableRow>
 <TableCell>Name</TableCell>
 <TableCell>Variables</TableCell>
 <TableCell>Hosts</TableCell>
 <TableCell>Remote</TableCell>
 <TableCell>Refs</TableCell>
 </TableRow>
 </TableHead>
 <TableBody>
 {inventory.profiles.map((p) => (
 <TableRow
 key={p.name}
 hover
 sx={{ cursor: 'pointer' }}
 onClick={() => navigate(`/profiles/${encodeURIComponent(p.name)}?machine=${encodeURIComponent(machine.name)}`)}
 >
 <TableCell>{p.name}</TableCell>
 <TableCell>{p.varNames.length}</TableCell>
 <TableCell>{p.hostsEntryCount}</TableCell>
 <TableCell>{p.remoteWritten ? '✓' : ''}</TableCell>
 <TableCell>{p.hasReferences ? '🔒' : ''}</TableCell>
 </TableRow>
 ))}
 </TableBody>
 </Table>
 )}

 {tab === 2 && (
 inventory.hosts ? (
 <Box>
 {inventory.hosts.appliedProfile && (
 <Chip label={content.machineDetail.appliedProfile(inventory.hosts.appliedProfile)} size="small" color="primary" sx={{ mb: 1 }} />
 )}
 <Paper variant="outlined" sx={{ p: 2, bgcolor: 'background.default', mb: 2 }}>
 <Typography component="pre" sx={{ fontFamily: '"JetBrains Mono", monospace', fontSize: '0.8rem', whiteSpace: 'pre-wrap', m: 0 }}>
 {inventory.hosts.hasManagedBlock ? content.machineDetail.hostsBlock : '(empty)'}
 </Typography>
 </Paper>
 <HostsTab machine={machine.name} hostsGranted={machine.caps.includes('hosts')} />
 </Box>
 ) : (
 <EmptyState message={content.machineDetail.notConfigured} />
 )
 )}

 {tab === 3 && (
 inventory.dotfiles ? (
 <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', gap: 1, py: 2 }}>
 <Typography variant="body2" color="text.secondary">Registered</Typography>
 <Typography variant="body2">{inventory.dotfiles.registered ? '✓' : ''}</Typography>
 <Typography variant="body2" color="text.secondary">Links OK</Typography>
 <Typography variant="body2">{inventory.dotfiles.linksOk}</Typography>
 <Typography variant="body2" color="text.secondary">Links broken</Typography>
 <Typography variant="body2">{inventory.dotfiles.linksBroken}</Typography>
 </Box>
 ) : (
 <EmptyState message={content.machineDetail.notConfigured} />
 )
 )}

 {tab === 4 && (
 inventory.packages ? (
 <Box sx={{ py: 2 }}>
 <Typography variant="body2" color="text.secondary" gutterBottom>Package file</Typography>
 <Typography variant="body2">{inventory.packages.packageFileExists ? 'present' : 'not found'}</Typography>
 </Box>
 ) : (
 <EmptyState message={content.machineDetail.notConfigured} />
 )
 )}

 {tab === 5 && <GrantsTab machine={machine.name} caps={machine.caps} onChanged={refresh} />}
 </>
 )}
 </Box>
 )
}
