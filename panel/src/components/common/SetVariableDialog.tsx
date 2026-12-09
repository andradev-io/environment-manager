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
        <TextField
          margin="dense"
          label={content.writes.valueLabel}
          type="text"
          fullWidth
          multiline
          value={value}
          onChange={(e) => setValue(e.target.value)}
          disabled={loading}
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
