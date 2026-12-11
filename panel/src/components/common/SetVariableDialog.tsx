import { useState } from 'react'
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
} from '@mui/material'
import { content } from '../../content'
import { useProfileWrite } from '../../hooks/useProfiles'
import { setProfileVariable } from '../../api/client'

// VALUE_FIELD_OPT_OUTS keep the typed value inside the page: values travel
// from the request body to the machine only, so no browser spell checker
// (some send the text to their vendor), writing assistant (Grammarly reads
// the data-gramm opt-outs), autofill, autocorrect or autocapitalize may see
// or change it.
const VALUE_FIELD_OPT_OUTS = {
  spellCheck: false,
  autoComplete: 'off',
  autoCorrect: 'off',
  autoCapitalize: 'off',
  'data-gramm': 'false',
  'data-gramm_editor': 'false',
  'data-enable-grammarly': 'false',
}

interface SetVariableDialogProps {
  open: boolean
  profile: string
  machine: string
  onClose: () => void
  // onApplied runs once per successful write, with the variable written. A
  // page closes the dialog here, so the typed value leaves the screen.
  onApplied?: (variable: string) => void
  // onSettled runs once per finished write attempt, after onApplied, failed
  // ones included, with the variable and whether the write succeeded: a
  // failed write (a relay timeout) may still have changed the value on the
  // machine. The dialog cannot be closed while an attempt runs.
  onSettled?: (variable: string, applied: boolean) => void
}

export function SetVariableDialog({ open, profile, machine, onClose, onApplied, onSettled }: SetVariableDialogProps) {
  const [variable, setVariable] = useState('')
  const [value, setValue] = useState('')
  const { loading, error, run, clear } = useProfileWrite()

  // handleSubmit tells the page the outcome once per attempt, from here and
  // never from the render body (a side effect there re-runs on every
  // render). The field cannot change while the write runs.
  const handleSubmit = async () => {
    const name = variable.trim()
    const applied = await run((signal) => setProfileVariable(profile, machine, name, value, signal))
    if (applied) {
      onApplied?.(name)
    }
    onSettled?.(name, applied)
  }

  // handleClose does nothing while a write runs: the hub relays a write it
  // received whatever the browser does next, so closing (Cancel, Escape, the
  // backdrop) would only hide the outcome of a change that may still land.
  // The hub answers within its relay timeout, and the answer says what
  // happened: onApplied on success (the page closes the dialog there), the
  // error here on a failure.
  const handleClose = () => {
    if (loading) {
      return
    }
    setVariable('')
    setValue('')
    clear()
    onClose()
  }

  return (
    <Dialog open={open} onClose={handleClose} maxWidth="xs" fullWidth>
      <DialogTitle>{content.writes.setDialogTitle(machine)}</DialogTitle>
      <DialogContent>
        <TextField
          autoFocus
          margin="dense"
          label={content.writes.variableLabel}
          type="text"
          fullWidth
          value={variable}
          onChange={(e) => setVariable(e.target.value)}
          disabled={loading}
        />
        {/* Multi-line, as a value may be. spellCheck on the field itself
            covers the hidden copy of the text MUI sizes the field with too. */}
        <TextField
          margin="dense"
          label={content.writes.valueLabel}
          type="text"
          fullWidth
          multiline
          spellCheck={false}
          value={value}
          onChange={(e) => setValue(e.target.value)}
          disabled={loading}
          slotProps={{ htmlInput: VALUE_FIELD_OPT_OUTS }}
        />
      </DialogContent>
      {error !== null && (
        <Alert severity="error" sx={{ mx: 3 }}>
          {error}
        </Alert>
      )}
      <DialogActions>
        <Button onClick={handleClose} variant="outlined" disabled={loading}>
          {content.writes.cancelButton}
        </Button>
        <Button
          onClick={handleSubmit}
          variant="contained"
          disabled={loading || variable.trim() === ''}
        >
          {loading ? content.common.loading : content.writes.confirmButton}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
