import { useState } from 'react'
import { Box, Button, Card, CardActionArea, CardContent, Chip, Grid, Typography } from '@mui/material'
import { useNavigate } from 'react-router-dom'
import { content } from '../content'
import { contentPhaseC } from '../contentPhaseC'
import { useMachines } from '../hooks/useMachines'
import { useTags } from '../hooks/usePhaseC'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { TagsEditor } from '../components/common/TagsEditor'
import { statusColors } from '../theme'

export function Machines() {
 const { machines, loading, error, refresh } = useMachines()
 const { tags, refresh: refreshTags } = useTags()
 const navigate = useNavigate()
 const [tagsTarget, setTagsTarget] = useState<string | null>(null)

 if (loading) return <LoadingState />
 if (error) return <ErrorState message={error} onRetry={refresh} />
 if (machines.length === 0) return <EmptyState message={content.machines.empty} />

 const onlineCount = machines.filter((m) => m.online).length

 return (
 <Box>
 <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
 <Typography variant="h4">{content.machines.title}</Typography>
 <Chip label={content.machines.onlineCount(onlineCount)} size="small" color="primary" variant="outlined" />
 </Box>

 <Grid container spacing={2}>
 {machines.map((machine) => (
 <Grid size={{ xs: 12, sm: 6, md: 4 }} key={machine.name}>
 <Card>
 <CardActionArea onClick={() => navigate(`/machines/${encodeURIComponent(machine.name)}`)}>
 <CardContent>
 <Box sx={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', mb: 1 }}>
 <Typography variant="h6">{machine.name}</Typography>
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

 {machine.system && (
 <Chip
 label={`${machine.system.os}/${machine.system.arch}`}
 size="small"
 variant="outlined"
 sx={{ mb: 1 }}
 />
 )}

 <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>
 {machine.lastSeen
 ? content.machines.lastSeen(new Date(machine.lastSeen).toLocaleString())
 : content.machines.lastSeenNever}
 </Typography>

 {machine.caps.length > 0 && (
 <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5, mt: 1 }}>
 {machine.caps.map((cap) => (
 <Chip key={cap} label={cap} size="small" variant="outlined" />
 ))}
 </Box>
 )}

 <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5, mt: 1, alignItems: 'center' }}>
 {(tags[machine.name] ?? []).map((tag) => (
 <Chip key={tag} label={tag} size="small" variant="outlined" color="primary" />
 ))}
 <Button
 size="small"
 variant="outlined"
 onClick={(e) => {
 e.stopPropagation()
 setTagsTarget(machine.name)
 }}
 >
 {contentPhaseC.tags.tagsLabel}
 </Button>
 </Box>
 </CardContent>
 </CardActionArea>
 </Card>
 </Grid>
 ))}
 </Grid>

 {tagsTarget && (
 <TagsEditor
 open
 machine={tagsTarget}
 initialTags={tags[tagsTarget] ?? []}
 onClose={() => setTagsTarget(null)}
 onSaved={refreshTags}
 />
 )}
 </Box>
 )
}
