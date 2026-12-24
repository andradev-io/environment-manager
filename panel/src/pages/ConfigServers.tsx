import { useState } from 'react'
import { Alert, Box, Button, Card, CardContent, Chip, Typography } from '@mui/material'
import { Link as RouterLink, useLocation } from 'react-router-dom'
import { deleteConfigServer } from '../api/configServers'
import type { SavedServer } from '../api/configServers'
import { EmptyState } from '../components/common/EmptyState'
import { ErrorState } from '../components/common/ErrorState'
import { errorText } from '../components/common/errorText'
import { LoadingState } from '../components/common/LoadingState'
import { SaveServerDialog } from '../components/config/SaveServerDialog'
import { contentConfigServers } from '../contentConfigServers'
import { useConfigServers } from '../hooks/useConfigServers'

// ConfigServersState is the history state of this page: firstRun is set by
// the finished setup, which ends here with its optional step.
export interface ConfigServersState {
  firstRun?: boolean
}

// FirstRunStep is the setup's last, optional step, above the page.
function FirstRunStep({ added }: { added: boolean }) {
  const t = contentConfigServers.firstRun
  return (
    <Alert
      severity="success"
      sx={{ mb: 3 }}
      action={
        <Button component={RouterLink} to="/machines" replace color="inherit" size="small" sx={{ whiteSpace: 'nowrap' }}>
          {added ? t.done : t.skip}
        </Button>
      }
    >
      <Typography variant="body2" sx={{ fontWeight: 700 }}>
        {t.title}
      </Typography>
      {!added && <Typography variant="body2">{t.text}</Typography>}
    </Alert>
  )
}

interface ServerCardProps {
  server: SavedServer
  busy: boolean
  onEdit: () => void
  onDelete: () => void
}

function ServerCard({ server, busy, onEdit, onDelete }: ServerCardProps) {
  const t = contentConfigServers
  return (
    <Card>
      <CardContent sx={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 2 }}>
        <Box sx={{ flex: '1 1 240px', minWidth: 0 }}>
          <Box sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
            <Typography component="h2" variant="h6" sx={{ wordBreak: 'break-all' }}>
              {server.name}
            </Typography>
            {server.default && <Chip label={t.defaultChip} size="small" color="primary" variant="outlined" />}
          </Box>
          <Typography variant="body2" color="text.secondary" sx={{ wordBreak: 'break-all' }}>
            {server.url}
          </Typography>
        </Box>
        <Box sx={{ display: 'flex', gap: 1 }}>
          <Button size="small" variant="outlined" aria-label={t.editLabel(server.name)} onClick={onEdit} disabled={busy}>
            {t.editButton}
          </Button>
          <Button size="small" variant="outlined" color="error" aria-label={t.deleteLabel(server.name)} onClick={onDelete} disabled={busy}>
            {t.deleteButton}
          </Button>
        </Box>
      </CardContent>
    </Card>
  )
}

// ConfigServers lists the config servers saved on the parent. The attach
// dialog offers them; saving one contacts no server and no machine.
export function ConfigServers() {
  const t = contentConfigServers
  const firstRun = (useLocation().state as ConfigServersState | null)?.firstRun === true
  const { servers, loading, error, refresh } = useConfigServers()
  const [editing, setEditing] = useState<SavedServer | 'new' | null>(null)
  const [saved, setSaved] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [deleteError, setDeleteError] = useState<string | null>(null)

  const open = (server: SavedServer | 'new') => {
    setSaved(null)
    setDeleteError(null)
    setEditing(server)
  }

  const handleDelete = async (name: string) => {
    if (!window.confirm(t.deleteConfirm(name))) {
      return
    }
    setSaved(null)
    setDeleteError(null)
    setDeleting(true)
    try {
      await deleteConfigServer(name)
    } catch (err) {
      setDeleteError(errorText(err))
    }
    setDeleting(false)
    refresh()
  }

  if (loading) {
    return <LoadingState />
  }

  return (
    <Box>
      {firstRun && <FirstRunStep added={servers.length > 0} />}
      <Box sx={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 2, mb: 1 }}>
        <Typography component="h1" variant="h4" sx={{ flex: 1 }}>
          {t.title}
        </Typography>
        <Button variant="contained" onClick={() => open('new')}>
          {t.addButton}
        </Button>
      </Box>
      <Typography color="text.secondary" sx={{ mb: 3 }}>
        {t.intro}
      </Typography>
      {saved && (
        <Alert severity="success" sx={{ mb: 2 }} onClose={() => setSaved(null)} closeText={t.closeNotice}>
          {t.saved(saved)}
        </Alert>
      )}
      {deleteError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => setDeleteError(null)} closeText={t.closeError}>
          {deleteError}
        </Alert>
      )}
      {error && <ErrorState message={error} onRetry={refresh} />}
      {!error && servers.length === 0 && <EmptyState message={t.empty} />}
      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
        {servers.map((server) => (
          <ServerCard
            key={server.name}
            server={server}
            busy={deleting}
            onEdit={() => open(server)}
            onDelete={() => void handleDelete(server.name)}
          />
        ))}
      </Box>
      {editing && (
        <SaveServerDialog
          server={editing === 'new' ? null : editing}
          makeDefault={!error && servers.length === 0}
          onClose={() => setEditing(null)}
          onSaved={(name) => {
            setEditing(null)
            setSaved(name)
            refresh()
          }}
        />
      )}
    </Box>
  )
}
