import { useState } from 'react'
import { Alert, Box, Button, Card, CardContent, Chip, Typography } from '@mui/material'
import { cancelInvite } from '../../api/invites'
import type { Invite } from '../../api/invites'
import { content } from '../../content'
import { contentInvites } from '../../contentInvites'
import { ConfirmDialog } from '../common/ConfirmDialog'
import { errorText } from '../common/errorText'

interface OpenInvitesProps {
  invites: Invite[]
  // onRefresh reads the machines and the invites again: a machine that used
  // its code moves from one list to the other.
  onRefresh: () => void
}

function InviteRow({ invite, onCancel }: { invite: Invite; onCancel: () => void }) {
  return (
    <Box sx={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 1, py: 1 }}>
      <Typography sx={{ fontWeight: 700, wordBreak: 'break-all' }}>{invite.name}</Typography>
      <Chip label={invite.role === 'ro' ? contentInvites.accessRo : contentInvites.accessRw} size="small" variant="outlined" />
      {invite.caps.map((cap) => (
        <Chip key={cap} label={cap} size="small" variant="outlined" />
      ))}
      <Typography variant="body2" color="text.secondary" sx={{ flex: '1 1 220px' }}>
        {contentInvites.openExpires(new Date(invite.expiresAt).toLocaleString())}
      </Typography>
      <Button size="small" variant="outlined" color="error" aria-label={contentInvites.cancelInviteLabel(invite.name)} onClick={onCancel}>
        {contentInvites.cancelInviteButton}
      </Button>
    </Box>
  )
}

// OpenInvites lists the invites no machine has used yet; nothing when there
// is none (and no failed cancel to report).
export function OpenInvites({ invites, onRefresh }: OpenInvitesProps) {
  const [target, setTarget] = useState<string | null>(null)
  const [cancelling, setCancelling] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const handleCancel = async (name: string) => {
    setCancelling(true)
    setError(null)
    try {
      await cancelInvite(name)
    } catch (err) {
      setError(errorText(err))
    }
    setCancelling(false)
    setTarget(null)
    onRefresh()
  }

  if (invites.length === 0 && error === null) return null

  return (
    <Card sx={{ mb: 3 }}>
      <CardContent>
        <Box sx={{ display: 'flex', alignItems: 'center', gap: 2 }}>
          <Typography component="h2" variant="h6" sx={{ flex: 1 }}>
            {contentInvites.openTitle}
          </Typography>
          <Button size="small" aria-label={contentInvites.refreshLabel} onClick={onRefresh}>
            {contentInvites.refreshButton}
          </Button>
        </Box>
        <Typography variant="body2" color="text.secondary">
          {contentInvites.openHelp}
        </Typography>
        {error && (
          <Alert severity="error" sx={{ mt: 1 }} onClose={() => setError(null)}>
            {error}
          </Alert>
        )}
        {invites.map((invite) => (
          <InviteRow key={invite.name} invite={invite} onCancel={() => setTarget(invite.name)} />
        ))}
      </CardContent>
      {target !== null && (
        <ConfirmDialog
          open
          title={contentInvites.cancelTitle(target)}
          message={contentInvites.cancelMessage}
          confirmLabel={contentInvites.cancelInviteButton}
          cancelLabel={contentInvites.keepButton}
          loadingLabel={content.common.loading}
          loading={cancelling}
          onClose={() => {
            if (!cancelling) setTarget(null)
          }}
          onConfirm={() => void handleCancel(target)}
        />
      )}
    </Card>
  )
}
