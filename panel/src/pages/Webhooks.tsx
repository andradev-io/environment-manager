import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Checkbox,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControlLabel,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  TextField,
  Typography,
} from '@mui/material'
import { contentPhaseD, WEBHOOK_EVENTS } from '../contentPhaseD'
import { content } from '../content'
import { useSubscriptions, useDeliveries } from '../hooks/usePhaseD'
import { createSubscription, deleteSubscription, resendDelivery } from '../api/phaseD'
import type { Subscription, Delivery } from '../api/phaseD'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { ConfirmDialog } from '../components/common/ConfirmDialog'

interface CreateDialogState {
  name: string
  url: string
  events: string[]
}

export function Webhooks() {
  const { subscriptions, loading, error, refresh } = useSubscriptions()
  const [dialog, setDialog] = useState<CreateDialogState | null>(null)
  const [dialogError, setDialogError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [createdSecret, setCreatedSecret] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Subscription | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [deleteError, setDeleteError] = useState<string | null>(null)
  const [deliveriesFor, setDeliveriesFor] = useState<Subscription | null>(null)

  const canSave =
    dialog !== null &&
    dialog.name.trim() !== '' &&
    dialog.url.trim() !== '' &&
    dialog.events.length > 0

  const openDialog = () => {
    setDialogError(null)
    setCreatedSecret(null)
    setDialog({ name: '', url: '', events: ['machine.online'] })
  }

  const handleCreate = async () => {
    if (!dialog || !canSave) return
    setSaving(true)
    setDialogError(null)
    try {
      const res = await createSubscription({
        name: dialog.name.trim(),
        url: dialog.url.trim(),
        events: dialog.events,
      })
      // The signing secret is returned exactly once and never retained:
      // it lives in state only while this dialog is open and is cleared on
      // close.
      setCreatedSecret(res.secret)
      setSaving(false)
      refresh()
    } catch (err) {
      setSaving(false)
      setDialogError(err instanceof Error ? err.message : String(err))
    }
  }

  const closeDialog = () => {
    setDialog(null)
    setCreatedSecret(null)
    setDialogError(null)
  }

  const handleDeleteConfirmed = async (id: string) => {
    setDeleting(true)
    setDeleteError(null)
    try {
      await deleteSubscription(id)
      setDeleting(false)
      setDeleteTarget(null)
      refresh()
    } catch (err) {
      setDeleting(false)
      setDeleteError(err instanceof Error ? err.message : String(err))
      setDeleteTarget(null)
    }
  }

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Typography variant="h4">{contentPhaseD.webhooks.title}</Typography>
        <Box sx={{ flex: 1 }} />
        <Button variant="contained" onClick={openDialog}>
          {contentPhaseD.webhooks.createButton}
        </Button>
      </Box>

      {deleteError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => setDeleteError(null)}>
          {contentPhaseD.webhooks.deleteError}: {deleteError}
        </Alert>
      )}

      {subscriptions.length === 0 ? (
        <EmptyState message={contentPhaseD.webhooks.empty} />
      ) : (
        <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
          {subscriptions.map((subscription) => (
            <Card key={subscription.id}>
              <CardContent>
                <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 1 }}>
                  <Typography variant="h6">{subscription.name}</Typography>
                  <Box sx={{ flex: 1 }} />
                  <Button size="small" variant="outlined" onClick={() => setDeliveriesFor(subscription)}>
                    {contentPhaseD.webhooks.deliveriesButton}
                  </Button>
                  <Button size="small" variant="outlined" color="error" onClick={() => setDeleteTarget(subscription)}>
                    {contentPhaseD.webhooks.deleteButton}
                  </Button>
                </Box>
                <Typography
                  variant="body2"
                  color="text.secondary"
                  sx={{ fontFamily: '"JetBrains Mono", monospace', mb: 1, wordBreak: 'break-all' }}
                >
                  {subscription.url}
                </Typography>
                <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5 }}>
                  {subscription.events.map((event) => (
                    <Chip key={event} label={event} size="small" variant="outlined" />
                  ))}
                </Box>
              </CardContent>
            </Card>
          ))}
        </Box>
      )}

      {dialog && (
        <Dialog open onClose={createdSecret ? undefined : closeDialog} maxWidth="xs" fullWidth>
          {createdSecret ? (
            <>
              <DialogTitle>{contentPhaseD.webhooks.createdTitle}</DialogTitle>
              <DialogContent>
                <Alert severity="warning" sx={{ mb: 2 }}>
                  {contentPhaseD.webhooks.createdWarning}
                </Alert>
                <Box
                  sx={{
                    fontFamily: '"JetBrains Mono", monospace',
                    p: 1.5,
                    border: '1px solid rgba(255,255,255,0.12)',
                    borderRadius: 1,
                    wordBreak: 'break-all',
                  }}
                >
                  {createdSecret}
                </Box>
                <Button
                  size="small"
                  variant="outlined"
                  sx={{ mt: 1 }}
                  onClick={() => void navigator.clipboard.writeText(createdSecret).catch(() => {})}
                >
                  {content.reveal.copyButton}
                </Button>
              </DialogContent>
              <DialogActions>
                <Button onClick={closeDialog} variant="contained">
                  {content.writes.confirmButton}
                </Button>
              </DialogActions>
            </>
          ) : (
            <>
              <DialogTitle>{contentPhaseD.webhooks.dialogTitle}</DialogTitle>
              <DialogContent>
                <TextField
                  autoFocus
                  margin="dense"
                  label={contentPhaseD.webhooks.nameLabel}
                  fullWidth
                  value={dialog.name}
                  onChange={(e) => setDialog({ ...dialog, name: e.target.value })}
                  disabled={saving}
                />
                <TextField
                  margin="dense"
                  label={contentPhaseD.webhooks.urlLabel}
                  helperText={contentPhaseD.webhooks.urlHelper}
                  fullWidth
                  value={dialog.url}
                  onChange={(e) => setDialog({ ...dialog, url: e.target.value })}
                  disabled={saving}
                />
                <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mt: 2 }}>
                  {contentPhaseD.webhooks.eventsLabel}
                </Typography>
                {WEBHOOK_EVENTS.map((event) => (
                  <FormControlLabel
                    key={event}
                    control={
                      <Checkbox
                        checked={dialog.events.includes(event)}
                        onChange={(e) =>
                          setDialog({
                            ...dialog,
                            events: e.target.checked
                              ? [...dialog.events, event]
                              : dialog.events.filter((ev) => ev !== event),
                          })
                        }
                        disabled={saving}
                      />
                    }
                    label={event}
                  />
                ))}
                {dialogError && (
                  <Alert severity="error" sx={{ mt: 2 }}>
                    {contentPhaseD.webhooks.createError}: {dialogError}
                  </Alert>
                )}
              </DialogContent>
              <DialogActions>
                <Button onClick={closeDialog} variant="outlined" disabled={saving}>
                  {content.writes.cancelButton}
                </Button>
                <Button onClick={() => void handleCreate()} variant="contained" disabled={saving || !canSave}>
                  {saving ? content.common.loading : contentPhaseD.webhooks.saveButton}
                </Button>
              </DialogActions>
            </>
          )}
        </Dialog>
      )}

      {deleteTarget && (
        <ConfirmDialog
          open
          title={contentPhaseD.webhooks.deleteConfirmTitle(deleteTarget.name)}
          message={contentPhaseD.webhooks.deleteConfirmMessage(deleteTarget.name)}
          confirmLabel={contentPhaseD.webhooks.deleteButton}
          cancelLabel={content.writes.cancelButton}
          loadingLabel={content.common.loading}
          loading={deleting}
          onClose={() => {
            if (!deleting) setDeleteTarget(null)
          }}
          onConfirm={() => void handleDeleteConfirmed(deleteTarget.id)}
        />
      )}

      {deliveriesFor && (
        <DeliveriesDialog
          subscription={deliveriesFor}
          onClose={() => setDeliveriesFor(null)}
        />
      )}
    </Box>
  )
}

function DeliveriesDialog({ subscription, onClose }: { subscription: Subscription; onClose: () => void }) {
  const { deliveries, loading, error, refresh } = useDeliveries(subscription.id)
  const [resendError, setResendError] = useState<string | null>(null)

  const handleResend = async (delivery: Delivery) => {
    setResendError(null)
    try {
      // The resend response carries the refreshed delivery row; the table
      // reloads from the server so the new attempt shows up.
      await resendDelivery(delivery.id)
      refresh()
    } catch (err) {
      setResendError(err instanceof Error ? err.message : String(err))
    }
  }

  return (
    <Dialog open onClose={onClose} maxWidth="md" fullWidth>
      <DialogTitle>{contentPhaseD.webhooks.deliveriesDialogTitle(subscription.name)}</DialogTitle>
      <DialogContent>
        {loading ? (
          <LoadingState />
        ) : error ? (
          <ErrorState message={`${contentPhaseD.webhooks.deliveriesError}: ${error}`} onRetry={refresh} />
        ) : deliveries.length === 0 ? (
          <Typography variant="body2" color="text.secondary">
            {contentPhaseD.webhooks.deliveriesEmpty}
          </Typography>
        ) : (
          <Table size="small">
            <TableHead>
              <TableRow>
                <TableCell>{contentPhaseD.webhooks.columnEvent}</TableCell>
                <TableCell>{contentPhaseD.webhooks.columnAttempt}</TableCell>
                <TableCell>{contentPhaseD.webhooks.columnStatus}</TableCell>
                <TableCell>{contentPhaseD.webhooks.columnHttpStatus}</TableCell>
                <TableCell>{contentPhaseD.webhooks.columnTime}</TableCell>
                <TableCell>{contentPhaseD.webhooks.columnActions}</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {deliveries.map((delivery) => (
                <TableRow key={delivery.id}>
                  <TableCell sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{delivery.event}</TableCell>
                  <TableCell>{delivery.attempt}</TableCell>
                  <TableCell>
                    <Chip
                      label={delivery.status}
                      size="small"
                      variant="outlined"
                      color={delivery.status === 'delivered' ? 'success' : 'error'}
                    />
                  </TableCell>
                  <TableCell>{delivery.httpStatus}</TableCell>
                  <TableCell>{new Date(delivery.ts).toLocaleString()}</TableCell>
                  <TableCell>
                    {delivery.status !== 'delivered' && (
                      <Button size="small" variant="outlined" onClick={() => void handleResend(delivery)}>
                        {contentPhaseD.webhooks.resendButton}
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
        {resendError && (
          <Alert severity="error" sx={{ mt: 2 }}>
            {contentPhaseD.webhooks.resendError}: {resendError}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} variant="outlined">
          {content.writes.cancelButton}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
