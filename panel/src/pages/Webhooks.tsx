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
import type { Subscription } from '../api/phaseD'
import { canSendAgain, groupDeliveries } from '../api/deliveries'
import type { DeliverySummary } from '../api/deliveries'
import { isValidResourceName } from '../api/names'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { ConfirmDialog } from '../components/common/ConfirmDialog'
import { ShowOnceSecret } from '../components/common/ShowOnceSecret'
import { errorText } from '../components/common/errorText'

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

  const nameValid = dialog !== null && isValidResourceName(dialog.name.trim())
  const canSave =
    dialog !== null &&
    nameValid &&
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
      setDialogError(errorText(err))
    }
  }

  const closeDialog = () => {
    setDialog(null)
    setCreatedSecret(null)
    setDialogError(null)
  }

  // Escape and backdrop clicks never close the dialog while the create
  // request runs (its answer holds the only copy of the secret) or while
  // the secret is on screen: only the explicit button does.
  const handleDialogClose = () => {
    if (saving || createdSecret !== null) return
    closeDialog()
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

  // The list's own loading and error states replace only the list: the
  // dialogs below stay mounted, so a failed refresh right after a create
  // cannot take the one-time secret off the screen.
  const renderList = () => {
    if (loading) return <LoadingState />
    if (error) return <ErrorState message={error} onRetry={refresh} />
    if (subscriptions.length === 0) return <EmptyState message={contentPhaseD.webhooks.empty} />
    return (
      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
        {subscriptions.map((subscription) => (
          <Card key={subscription.id}>
            <CardContent>
              <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 1 }}>
                <Typography variant="h6">{subscription.name}</Typography>
                <Box sx={{ flex: 1 }} />
                <Button
                  size="small"
                  variant="outlined"
                  aria-label={contentPhaseD.webhooks.deliveriesLabel(subscription.name)}
                  onClick={() => setDeliveriesFor(subscription)}
                >
                  {contentPhaseD.webhooks.deliveriesButton}
                </Button>
                <Button
                  size="small"
                  variant="outlined"
                  color="error"
                  aria-label={contentPhaseD.webhooks.deleteLabel(subscription.name)}
                  onClick={() => setDeleteTarget(subscription)}
                >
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
                {(subscription.events ?? []).map((event) => (
                  <Chip key={event} label={event} size="small" variant="outlined" />
                ))}
              </Box>
            </CardContent>
          </Card>
        ))}
      </Box>
    )
  }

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

      {renderList()}

      {dialog && (
        <Dialog open onClose={handleDialogClose} maxWidth="xs" fullWidth>
          {createdSecret ? (
            <>
              <DialogTitle>{contentPhaseD.webhooks.createdTitle}</DialogTitle>
              <DialogContent>
                <Alert severity="warning" sx={{ mb: 2 }}>
                  {contentPhaseD.webhooks.createdWarning}
                </Alert>
                <ShowOnceSecret secret={createdSecret} />
              </DialogContent>
              <DialogActions>
                <Button onClick={closeDialog} variant="contained">
                  {contentPhaseD.webhooks.createdCloseButton}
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
                  error={dialog.name.trim() !== '' && !nameValid}
                  helperText={contentPhaseD.webhooks.nameRule}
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

type Notice = { severity: 'success' | 'error'; text: string }

function statusColor(status: string): 'success' | 'error' | 'default' {
  if (status === 'delivered') return 'success'
  if (status === 'failed') return 'error'
  return 'default'
}

function DeliveriesDialog({ subscription, onClose }: { subscription: Subscription; onClose: () => void }) {
  const { deliveries, loading, fetching, error, refresh } = useDeliveries(subscription.id)
  // Delivery ids whose send-again request is on its way: their button is
  // off until the hub answers, so one click queues one delivery.
  const [sending, setSending] = useState<ReadonlySet<string>>(() => new Set())
  const [notice, setNotice] = useState<Notice | null>(null)
  const summaries = groupDeliveries(deliveries)

  const markSending = (id: string, on: boolean) => {
    setSending((prev) => {
      const next = new Set(prev)
      if (on) {
        next.add(id)
      } else {
        next.delete(id)
      }
      return next
    })
  }

  const handleSendAgain = async (summary: DeliverySummary) => {
    if (sending.has(summary.id)) return
    markSending(summary.id, true)
    setNotice(null)
    try {
      // 202: the hub queued the stored payload as a NEW delivery and runs
      // its attempts in the background; the answer only says it is queued.
      const res = await resendDelivery(summary.id)
      const queuedId = typeof res?.deliveryId === 'string' ? res.deliveryId : ''
      setNotice({ severity: 'success', text: contentPhaseD.webhooks.sendAgainQueued(queuedId) })
      refresh()
    } catch (err) {
      setNotice({ severity: 'error', text: `${contentPhaseD.webhooks.resendError}: ${errorText(err)}` })
    } finally {
      markSending(summary.id, false)
    }
  }

  const renderTable = () => {
    if (loading) return <LoadingState />
    if (error) return <ErrorState message={`${contentPhaseD.webhooks.deliveriesError}: ${error}`} onRetry={refresh} />
    if (summaries.length === 0) {
      return (
        <Typography variant="body2" color="text.secondary">
          {contentPhaseD.webhooks.deliveriesEmpty}
        </Typography>
      )
    }
    return (
      <Table size="small">
        <TableHead>
          <TableRow>
            <TableCell>{contentPhaseD.webhooks.columnEvent}</TableCell>
            <TableCell>{contentPhaseD.webhooks.columnAttempts}</TableCell>
            <TableCell>{contentPhaseD.webhooks.columnStatus}</TableCell>
            <TableCell>{contentPhaseD.webhooks.columnHttpStatus}</TableCell>
            <TableCell>{contentPhaseD.webhooks.columnLastError}</TableCell>
            <TableCell>{contentPhaseD.webhooks.columnTime}</TableCell>
            <TableCell>{contentPhaseD.webhooks.columnActions}</TableCell>
          </TableRow>
        </TableHead>
        <TableBody>
          {summaries.map((summary) => (
            <TableRow key={summary.id}>
              <TableCell>
                <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>
                  {summary.event}
                </Typography>
                {summary.resendOf && (
                  <Typography variant="caption" color="text.secondary">
                    {contentPhaseD.webhooks.resendOf(summary.resendOf)}
                  </Typography>
                )}
              </TableCell>
              <TableCell>{summary.attempts}</TableCell>
              <TableCell>
                <Chip label={summary.status} size="small" variant="outlined" color={statusColor(summary.status)} />
                {summary.nextRetryAt && (
                  <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>
                    {contentPhaseD.webhooks.nextRetry(new Date(summary.nextRetryAt).toLocaleString())}
                  </Typography>
                )}
              </TableCell>
              <TableCell>{summary.httpStatus ?? ''}</TableCell>
              <TableCell>{summary.lastError ?? ''}</TableCell>
              <TableCell>{new Date(summary.ts).toLocaleString()}</TableCell>
              <TableCell>
                {canSendAgain(summary) && (
                  <Button
                    size="small"
                    variant="outlined"
                    aria-label={contentPhaseD.webhooks.sendAgainLabel(summary.event, summary.id)}
                    disabled={sending.has(summary.id)}
                    onClick={() => void handleSendAgain(summary)}
                  >
                    {contentPhaseD.webhooks.sendAgainButton}
                  </Button>
                )}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    )
  }

  return (
    <Dialog open onClose={onClose} maxWidth="md" fullWidth>
      <DialogTitle>{contentPhaseD.webhooks.deliveriesDialogTitle(subscription.name)}</DialogTitle>
      <DialogContent>
        {notice && (
          <Alert
            severity={notice.severity}
            sx={{ mb: 2 }}
            onClose={() => setNotice(null)}
            closeText={contentPhaseD.webhooks.sendAgainNoticeCloseLabel}
          >
            {notice.text}
          </Alert>
        )}
        {renderTable()}
      </DialogContent>
      <DialogActions>
        <Button onClick={refresh} disabled={fetching}>
          {contentPhaseD.webhooks.refreshButton}
        </Button>
        <Button onClick={onClose} variant="outlined">
          {contentPhaseD.webhooks.closeButton}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
