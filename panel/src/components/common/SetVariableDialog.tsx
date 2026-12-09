import { useEffect, useState } from 'react'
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
  // onSettled runs once per finished write attempt, failed or cancelled
  // ones included: a failed write (a relay timeout) may still have changed
  // the value on the machine.
  onSettled?: () => void
}

export function SetVariableDialog({ open, profile, machine, onClose, onApplied, onSettled }: SetVariableDialogProps) {
  const [variable, setVariable] = useState('')
  const [value, setValue] = useState('')
  const { loading, error, done, run, clear } = useProfileWrite()

  const handleSubmit = async () => {
    // run never throws: it keeps the outcome in loading, error and done.
    await run((signal) => setProfileVariable(profile, machine, variable.trim(), value, signal))
    onSettled?.()
  }

  const handleClose = () => {
    setVariable('')
    setValue('')
    clear()
    onClose()
  }

  // Notify the parent once per successful write (never from the render body:
  // that is a side effect and re-triggers on every re-render).
  useEffect(() => {
    if (done && onApplied) {
      onApplied(variable.trim())
    }
  }, [done]) // eslint-disable-line react-hooks/exhaustive-deps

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
        <Button onClick={handleClose} variant="outlined">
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
