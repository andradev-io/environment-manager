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
 Typography,
} from '@mui/material'
import { useNavigate, useParams } from 'react-router-dom'
import { content } from '../content'
import { useMachine } from '../hooks/useMachines'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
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
 <Paper variant="outlined" sx={{ p: 2, bgcolor: 'background.default' }}>
 <Typography component="pre" sx={{ fontFamily: '"JetBrains Mono", monospace', fontSize: '0.8rem', whiteSpace: 'pre-wrap', m: 0 }}>
 {inventory.hosts.managedBlock || '(empty)'}
 </Typography>
 </Paper>
 </Box>
 ) : (
 <EmptyState message={content.machineDetail.notConfigured} />
 )
 )}

 {tab === 3 && (
 inventory.dotfiles ? (
 <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', gap: 1, py: 2 }}>
 <Typography variant="body2" color="text.secondary">Repository</Typography>
 <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{inventory.dotfiles.repoUrl}</Typography>
 <Typography variant="body2" color="text.secondary">Branch</Typography>
 <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{inventory.dotfiles.branch}</Typography>
 <Typography variant="body2" color="text.secondary">Status</Typography>
 <Typography variant="body2">{inventory.dotfiles.behind} behind, {inventory.dotfiles.ahead} ahead</Typography>
 <Typography variant="body2" color="text.secondary">Links</Typography>
 <Typography variant="body2">{inventory.dotfiles.linkCount}</Typography>
 </Box>
 ) : (
 <EmptyState message={content.machineDetail.notConfigured} />
 )
 )}

 {tab === 4 && (
 inventory.packages ? (
 <Box sx={{ py: 2 }}>
 <Typography variant="body2" color="text.secondary" gutterBottom>Groups</Typography>
 <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5, mb: 2 }}>
 {inventory.packages.groups.map((g) => (
 <Chip key={g} label={g} size="small" variant="outlined" />
 ))}
 </Box>
 <Table size="small">
 <TableHead>
 <TableRow>
 <TableCell>Package</TableCell>
 <TableCell>Status</TableCell>
 </TableRow>
 </TableHead>
 <TableBody>
 {inventory.packages.packages.map((pkg) => (
 <TableRow key={pkg.id}>
 <TableCell>{pkg.id}</TableCell>
 <TableCell>{pkg.present ? '✓' : '✗'}</TableCell>
 </TableRow>
 ))}
 </TableBody>
 </Table>
 </Box>
 ) : (
 <EmptyState message={content.machineDetail.notConfigured} />
 )
 )}
 </>
 )}
 </Box>
 )
}