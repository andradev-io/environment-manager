import { useState } from 'react'
import type { FormEvent } from 'react'
import { Alert, Button, Checkbox, Dialog, DialogActions, DialogContent, DialogTitle, FormControlLabel, TextField } from '@mui/material'
import { saveConfigServer } from '../../api/configServers'
import type { SavedServer } from '../../api/configServers'
import { contentConfigServers } from '../../contentConfigServers'
import { errorText } from '../common/errorText'
import { attachServerToSend, isServerName, serverInputError } from './attachRules'
import { PLAIN_FIELD } from './plainField'

interface SaveServerDialogProps {
  // server is the saved server to change; null adds a new one.
  server: SavedServer | null
  // makeDefault is the first state of a new server's default box.
  makeDefault: boolean
  onClose: () => void
  onSaved: (name: string) => void
}

function inputError(name: string, url: string): string | null {
  const t = contentConfigServers.form
  if (!isServerName(name)) {
    return t.badName
  }
  return url === '' ? t.urlRequired : serverInputError(url)
}

// SaveServerDialog adds or changes a saved config server. Its rules are the
// hub's, checked here first so the answer comes at once.
export function SaveServerDialog({ server, makeDefault, onClose, onSaved }: SaveServerDialogProps) {
  const t = contentConfigServers.form
  const [name, setName] = useState(server?.name ?? '')
  const [url, setUrl] = useState(server?.url ?? '')
  const [isDefault, setIsDefault] = useState(server?.default ?? makeDefault)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (saving) {
      return
    }
    const target = name.trim()
    const address = attachServerToSend(url)
    const refusal = inputError(target, address)
    setError(refusal)
    if (refusal !== null) {
      return
    }
    // An edit that leaves the box alone leaves the default alone: the list
    // this page shows may be older than the hub's.
    const body = server?.default === isDefault ? { url: address } : { url: address, default: isDefault }
    setSaving(true)
    try {
      await saveConfigServer(target, body, server === null)
    } catch (err) {
      setError(errorText(err))
      setSaving(false)
      return
    }
    onSaved(target)
  }

  return (
    <Dialog
      open
      onClose={saving ? undefined : onClose}
      maxWidth="sm"
      fullWidth
      slotProps={{ paper: { component: 'form', noValidate: true, onSubmit: (e: FormEvent) => void handleSubmit(e) } as object }}
    >
      <DialogTitle>{server ? t.titleEdit(server.name) : t.titleNew}</DialogTitle>
      <DialogContent>
        {error && (
          <Alert severity="error" sx={{ mb: 2 }}>
            {error}
          </Alert>
        )}
        <TextField
          autoFocus={server === null}
          margin="dense"
          fullWidth
          label={t.nameLabel}
          helperText={server ? undefined : t.nameHelper}
          value={name}
          onChange={(e) => setName(e.target.value)}
          disabled={saving || server !== null}
          slotProps={{ htmlInput: PLAIN_FIELD }}
        />
        <TextField
          autoFocus={server !== null}
          margin="dense"
          fullWidth
          label={t.urlLabel}
          placeholder={t.urlPlaceholder}
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          disabled={saving}
          slotProps={{ htmlInput: { ...PLAIN_FIELD, inputMode: 'url' } }}
        />
        <FormControlLabel
          control={<Checkbox checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)} disabled={saving} />}
          label={t.defaultLabel}
        />
      </DialogContent>
      <DialogActions>
        <Button variant="outlined" onClick={onClose} disabled={saving}>
          {t.cancel}
        </Button>
        <Button type="submit" variant="contained" disabled={saving}>
          {t.save}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
