import { useState } from 'react'
import {
  Alert,
  Button,
  Checkbox,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControlLabel,
  FormHelperText,
  MenuItem,
  TextField,
  Typography,
} from '@mui/material'
import { createInvite } from '../../api/invites'
import type { Invite, InviteCap, InviteRole, InvitesResponse } from '../../api/invites'
import { isValidResourceName } from '../../api/names'
import { content } from '../../content'
import { contentInvites } from '../../contentInvites'
import { errorText } from '../common/errorText'
import { ShowOnceSecret } from '../common/ShowOnceSecret'

interface InviteDialogProps {
  // target says where the machine will connect; null until it is known.
  target: InvitesResponse | null
  onCreated: () => void
  onClose: () => void
}

interface FormState {
  name: string
  role: InviteRole
  expires: string
  inventory: boolean
  hosts: boolean
  totp: string
}

const EMPTY_FORM: FormState = { name: '', role: 'rw', expires: '15m', inventory: true, hosts: false, totp: '' }

const EXPIRES = [
  { value: '15m', label: contentInvites.expires15m },
  { value: '1h', label: contentInvites.expires1h },
  { value: '24h', label: contentInvites.expires24h },
]

function capsOf(form: FormState): InviteCap[] {
  const caps: InviteCap[] = []
  if (form.inventory) caps.push('inventory')
  if (form.hosts) caps.push('hosts')
  return caps
}

function AddressNote({ target }: { target: InvitesResponse }) {
  if (target.addressError) {
    return <Alert severity="error" sx={{ mb: 1 }}>{target.addressError}</Alert>
  }
  if (target.loopback) {
    return <Alert severity="warning" sx={{ mb: 1 }}>{contentInvites.addressLoopback(target.address)}</Alert>
  }
  return (
    <Typography variant="body2" color="text.secondary">
      {contentInvites.addressLine(target.address)}
    </Typography>
  )
}

interface CreatedProps {
  code: string
  invite: Invite
  onClose: () => void
}

// Created shows the command that holds the join code, the only time the hub
// gives it out.
function Created({ code, invite, onClose }: CreatedProps) {
  return (
    <>
      <DialogTitle>{contentInvites.createdTitle(invite.name)}</DialogTitle>
      <DialogContent>
        <Alert severity="warning" sx={{ mb: 2 }}>
          {contentInvites.createdWarning(new Date(invite.expiresAt).toLocaleString())}
        </Alert>
        <ShowOnceSecret secret={`envmgr join ${code}`} />
        <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>
          {contentInvites.createdHelp}
        </Typography>
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} variant="contained">
          {contentInvites.doneButton}
        </Button>
      </DialogActions>
    </>
  )
}

// InviteDialog asks what the new machine may do and shows its join command
// once. The code lives in this dialog's state only and is gone when it closes.
export function InviteDialog({ target, onCreated, onClose }: InviteDialogProps) {
  const t = contentInvites
  const [form, setForm] = useState<FormState>(EMPTY_FORM)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [created, setCreated] = useState<{ code: string; invite: Invite } | null>(null)

  const change = (patch: Partial<FormState>) => setForm((prev) => ({ ...prev, ...patch }))
  const name = form.name.trim()
  const nameValid = isValidResourceName(name)
  const canSave = nameValid && form.totp.length === 6 && !target?.addressError && !saving

  const handleCreate = async () => {
    if (!canSave) return
    // A code is good for one attempt, so the field is cleared whatever the
    // outcome.
    change({ totp: '' })
    setSaving(true)
    setError(null)
    try {
      setCreated(await createInvite({ name, role: form.role, caps: capsOf(form), expires: form.expires, totp: form.totp }))
      onCreated()
    } catch (err) {
      setError(errorText(err))
    }
    setSaving(false)
  }

  // Escape and backdrop clicks close neither a running create (its answer
  // holds the only copy of the code) nor the code itself.
  const handleClose = () => {
    if (!saving && created === null) onClose()
  }

  return (
    <Dialog open onClose={handleClose} maxWidth="sm" fullWidth>
      {created ? (
        <Created code={created.code} invite={created.invite} onClose={onClose} />
      ) : (
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault()
            void handleCreate()
          }}
        >
          <DialogTitle>{t.title}</DialogTitle>
          <DialogContent>
            {target && <AddressNote target={target} />}
            <TextField
              autoFocus
              margin="dense"
              label={t.nameLabel}
              fullWidth
              value={form.name}
              onChange={(e) => change({ name: e.target.value })}
              disabled={saving}
              error={name !== '' && !nameValid}
              helperText={t.nameHelper}
            />
            <TextField
              select
              margin="dense"
              label={t.accessLabel}
              fullWidth
              value={form.role}
              onChange={(e) => change({ role: e.target.value as InviteRole })}
              disabled={saving}
            >
              <MenuItem value="rw">{t.accessRw}</MenuItem>
              <MenuItem value="ro">{t.accessRo}</MenuItem>
            </TextField>
            <TextField
              select
              margin="dense"
              label={t.expiresLabel}
              fullWidth
              value={form.expires}
              onChange={(e) => change({ expires: e.target.value })}
              disabled={saving}
            >
              {EXPIRES.map(({ value, label }) => (
                <MenuItem key={value} value={value}>
                  {label}
                </MenuItem>
              ))}
            </TextField>
            <FormControlLabel
              sx={{ mt: 1 }}
              control={<Checkbox checked={form.inventory} onChange={(e) => change({ inventory: e.target.checked })} disabled={saving} />}
              label={t.inventoryLabel}
            />
            <FormHelperText sx={{ mt: 0, ml: 4 }}>{t.inventoryHelper}</FormHelperText>
            <FormControlLabel
              control={<Checkbox checked={form.hosts} onChange={(e) => change({ hosts: e.target.checked })} disabled={saving} />}
              label={t.hostsLabel}
            />
            <FormHelperText sx={{ mt: 0, ml: 4, mb: 1 }}>{t.hostsHelper}</FormHelperText>
            <TextField
              margin="dense"
              label={content.reveal.totpLabel}
              type="text"
              inputMode="numeric"
              autoComplete="one-time-code"
              fullWidth
              value={form.totp}
              onChange={(e) => change({ totp: e.target.value.replace(/\D/g, '').slice(0, 6) })}
              disabled={saving}
              helperText={t.totpHelper}
            />
            {error && (
              <Alert severity="error" sx={{ mt: 2 }}>
                {error}
              </Alert>
            )}
          </DialogContent>
          <DialogActions>
            <Button onClick={onClose} variant="outlined" disabled={saving}>
              {t.cancelButton}
            </Button>
            <Button type="submit" variant="contained" disabled={!canSave}>
              {saving ? content.common.loading : t.createButton}
            </Button>
          </DialogActions>
        </form>
      )}
    </Dialog>
  )
}
