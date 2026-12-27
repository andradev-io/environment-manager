import { useState } from 'react'
import { Alert, Box, Button, Card, CardActionArea, CardContent, Chip, Grid, Typography } from '@mui/material'
import { useNavigate } from 'react-router-dom'
import { content } from '../content'
import { contentInvites } from '../contentInvites'
import { contentPhaseC } from '../contentPhaseC'
import { useInvites } from '../hooks/useInvites'
import { useMachines } from '../hooks/useMachines'
import { useTags } from '../hooks/usePhaseC'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { TagsEditor } from '../components/common/TagsEditor'
import { InviteDialog } from '../components/invites/InviteDialog'
import { OpenInvites } from '../components/invites/OpenInvites'
import { statusColors } from '../theme'

export function Machines() {
  const { machines, loading, error, refresh } = useMachines()
  const { tags, fetching: tagsFetching, error: tagsError, refresh: refreshTags } = useTags()
  const { data: invites, error: invitesError, refresh: refreshInvites } = useInvites()
  const navigate = useNavigate()
  const [inviting, setInviting] = useState(false)
  const [tagsTarget, setTagsTarget] = useState<string | null>(null)
  // The editor saves a machine's WHOLE tag set, so it may only start from a
  // tag list that really loaded and is current: an empty list from a failed
  // or pending request (or a stale one while a refresh runs) would replace
  // the machine's real tags on save.
  const tagsReady = !tagsFetching && tagsError === null

  const onlineCount = machines.filter((m) => m.online).length

  const refreshAll = () => {
    refresh()
    refreshInvites()
  }

  // The list's own loading, error and empty states replace only the list: the
  // invite dialog stays mounted, so a failed refresh right after a create
  // cannot take the one-time command off the screen.
  const renderMachines = () => {
    if (loading) return <LoadingState />
    if (error) return <ErrorState message={error} onRetry={refresh} />
    if (machines.length === 0) return <EmptyState message={content.machines.empty} />
    return (
      <Grid container spacing={2}>
        {machines.map((machine) => {
          const caps = machine.caps ?? []
          return (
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

                    {caps.length > 0 && (
                      <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5, mt: 1 }}>
                        {caps.map((cap) => (
                          <Chip key={cap} label={cap} size="small" variant="outlined" />
                        ))}
                      </Box>
                    )}
                  </CardContent>
                </CardActionArea>
                {/* Outside the action area: a button may not sit inside
                    another button. */}
                <CardContent sx={{ pt: 0, display: 'flex', flexWrap: 'wrap', gap: 0.5, alignItems: 'center' }}>
                  {(tags[machine.name] ?? []).map((tag) => (
                    <Chip key={tag} label={tag} size="small" variant="outlined" color="primary" />
                  ))}
                  <Button
                    size="small"
                    variant="outlined"
                    aria-label={contentPhaseC.tags.tagsLabelFor(machine.name)}
                    disabled={!tagsReady}
                    onClick={() => setTagsTarget(machine.name)}
                  >
                    {contentPhaseC.tags.tagsLabel}
                  </Button>
                </CardContent>
              </Card>
            </Grid>
          )
        })}
      </Grid>
    )
  }

  return (
    <Box>
      <Box sx={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 2, mb: 3 }}>
        <Typography variant="h4">{content.machines.title}</Typography>
        <Chip label={content.machines.onlineCount(onlineCount)} size="small" color="primary" variant="outlined" />
        <Box sx={{ flex: 1 }} />
        <Button variant="contained" onClick={() => setInviting(true)}>
          {contentInvites.button}
        </Button>
      </Box>

      {tagsError !== null && (
        <Alert
          severity="warning"
          sx={{ mb: 2 }}
          action={
            <Button color="inherit" size="small" onClick={refreshTags}>
              {content.common.retry}
            </Button>
          }
        >
          {content.machines.tagsLoadError(tagsError)}
        </Alert>
      )}

      {invitesError !== null && (
        <Alert
          severity="warning"
          sx={{ mb: 2 }}
          action={
            <Button color="inherit" size="small" onClick={refreshInvites}>
              {contentInvites.refreshButton}
            </Button>
          }
        >
          {contentInvites.openLoadError(invitesError)}
        </Alert>
      )}
      <OpenInvites invites={invites?.invites ?? []} onRefresh={refreshAll} />

      {renderMachines()}

      {inviting && (
        <InviteDialog
          target={invites}
          onCreated={refreshInvites}
          onClose={() => {
            setInviting(false)
            refreshAll()
          }}
        />
      )}

      {/* Opened only from a ready tag list (the button is off otherwise); it
          keeps its own state from then on, through the refresh a save starts. */}
      {tagsTarget && (
        <TagsEditor
          key={tagsTarget}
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
