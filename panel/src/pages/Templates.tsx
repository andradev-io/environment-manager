import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
  Typography,
} from '@mui/material'
import { contentPhaseC } from '../contentPhaseC'
import { content } from '../content'
import { useTemplates } from '../hooks/usePhaseC'
import { putTemplate, deleteTemplate, pushTemplate } from '../api/phasec'
import type { FanoutResult, TemplateVars } from '../api/phasec'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { errorText } from '../components/common/errorText'

interface VarRow {
  variable: string
  value: string
  // stored marks a variable the parent already holds: its name is fixed and
  // an empty value keeps the stored one (the panel never sees it).
  stored: boolean
}

// buildVars turns the dialog rows into the PUT body. A stored variable left
// empty is sent as null (keep the stored value); a typed value replaces it;
// a variable that is not listed is removed by the PUT.
function buildVars(rows: readonly VarRow[]): { vars: TemplateVars } | { error: string } {
  const vars: TemplateVars = {}
  for (const row of rows) {
    const key = row.variable.trim()
    if (key === '') {
      continue
    }
    if (Object.hasOwn(vars, key)) {
      return { error: contentPhaseC.templates.duplicateVariable(key) }
    }
    vars[key] = row.stored && row.value === '' ? null : row.value
  }
  return { vars }
}

// rowName names a dialog row's Value field and Remove button for assistive
// technology: the row's variable, its position while the name is empty, and
// both when an earlier row has the same variable (Save refuses that, and
// until it is fixed the two rows' controls are still told apart).
function rowName(rows: readonly VarRow[], index: number): string {
  const position = contentPhaseC.templates.unnamedRow(index + 1)
  const variable = rows[index].variable.trim()
  if (variable === '') {
    return position
  }
  const repeated = rows.slice(0, index).some((row) => row.variable.trim() === variable)
  return repeated ? contentPhaseC.templates.repeatedRow(variable, position) : variable
}

interface TemplateDialogState {
  name: string
  isNew: boolean
  rows: VarRow[]
}

interface PushDialogState {
  template: string
  tags: string
  running: boolean
  results: FanoutResult[] | null
  error: string | null
}

export function Templates() {
  const { templates, loading, error, refresh } = useTemplates()
  const [dialog, setDialog] = useState<TemplateDialogState | null>(null)
  const [dialogError, setDialogError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [deleteError, setDeleteError] = useState<string | null>(null)
  const [push, setPush] = useState<PushDialogState | null>(null)

  const openNew = () => {
    setDialogError(null)
    setSaved(false)
    setDialog({ name: '', isNew: true, rows: [{ variable: '', value: '', stored: false }] })
  }

  const openEdit = (name: string, varNames: string[]) => {
    setDialogError(null)
    setSaved(false)
    // Values are never echoed back by the API: the edit dialog starts with
    // the variable NAMES only and empty values, which keep what is stored.
    setDialog({ name, isNew: false, rows: varNames.map((v) => ({ variable: v, value: '', stored: true })) })
  }

  const handleSave = async () => {
    if (!dialog) return
    const name = dialog.name.trim()
    if (name === '') {
      setDialogError('Name is required')
      return
    }
    const built = buildVars(dialog.rows)
    if ('error' in built) {
      setDialogError(built.error)
      return
    }
    setSaving(true)
    setDialogError(null)
    setSaved(false)
    try {
      // A new template is created with ?create=1, so an existing template of
      // the same name is refused (409) instead of silently replaced.
      await putTemplate(name, built.vars, { create: dialog.isNew })
      // Values are typed once and never shown again: clear the form and
      // refresh from the server (which returns names only).
      setSaving(false)
      setSaved(true)
      setDialog(null)
      refresh()
    } catch (err) {
      setSaving(false)
      setDialogError(errorText(err))
    }
  }

  const closeTemplateDialog = () => {
    if (!saving) setDialog(null)
  }

  const handleDelete = async (name: string) => {
    if (!window.confirm(contentPhaseC.templates.deleteConfirm(name))) return
    setDeleteError(null)
    try {
      await deleteTemplate(name)
      refresh()
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : String(err))
    }
  }

  const openPush = (template: string) => {
    setPush({ template, tags: '', running: false, results: null, error: null })
  }

  const handlePush = async () => {
    if (!push) return
    const tags = push.tags.split(',').map((t) => t.trim()).filter((t) => t !== '')
    setPush({ ...push, running: true, error: null, results: null })
    try {
      const res = await pushTemplate(tags, push.template)
      setPush((prev) => (prev ? { ...prev, running: false, results: res.results } : prev))
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err)
      setPush((prev) => (prev ? { ...prev, running: false, error: message } : prev))
    }
  }

  // closePush does nothing while a push runs: the hub relays to every
  // machine whatever the browser does next, so closing (Cancel, Escape, the
  // backdrop) would only hide the outcome, and the answer would land in the
  // next push dialog opened. The dialog says what happened once the hub
  // answers.
  const closePush = () => {
    if (!push?.running) setPush(null)
  }

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Typography variant="h4">{contentPhaseC.templates.title}</Typography>
        <Box sx={{ flex: 1 }} />
        <Button variant="contained" onClick={openNew}>
          {contentPhaseC.templates.createButton}
        </Button>
      </Box>

      {deleteError && (
        <Alert
          severity="error"
          sx={{ mb: 2 }}
          onClose={() => setDeleteError(null)}
          closeText={contentPhaseC.templates.deleteErrorCloseLabel}
        >
          {deleteError}
        </Alert>
      )}

      {templates.length === 0 ? (
        <EmptyState message={contentPhaseC.templates.empty} />
      ) : (
        <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
          {templates.map((template) => (
            <Card key={template.name}>
              <CardContent>
                <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 1 }}>
                  <Typography variant="h6">{template.name}</Typography>
                  <Box sx={{ flex: 1 }} />
                  <Button
                    size="small"
                    variant="outlined"
                    aria-label={contentPhaseC.templates.editLabel(template.name)}
                    onClick={() => openEdit(template.name, template.varNames)}
                  >
                    {contentPhaseC.templates.editButton}
                  </Button>
                  <Button
                    size="small"
                    variant="outlined"
                    aria-label={contentPhaseC.templates.pushLabel(template.name)}
                    onClick={() => openPush(template.name)}
                  >
                    {contentPhaseC.templates.pushButton}
                  </Button>
                  <Button
                    size="small"
                    variant="outlined"
                    color="error"
                    aria-label={contentPhaseC.templates.deleteLabel(template.name)}
                    onClick={() => void handleDelete(template.name)}
                  >
                    {contentPhaseC.templates.deleteButton}
                  </Button>
                </Box>
                {template.varNames.length === 0 ? (
                  <Typography variant="body2" color="text.secondary">No variables</Typography>
                ) : (
                  <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5 }}>
                    {template.varNames.map((varName) => (
                      <Chip
                        key={varName}
                        label={varName}
                        size="small"
                        variant="outlined"
                        sx={{ fontFamily: '"JetBrains Mono", monospace' }}
                      />
                    ))}
                  </Box>
                )}
              </CardContent>
            </Card>
          ))}
        </Box>
      )}

      {dialog && (
        <Dialog open onClose={closeTemplateDialog} maxWidth="xs" fullWidth>
          <DialogTitle>
            {dialog.isNew ? contentPhaseC.templates.dialogTitleNew : contentPhaseC.templates.dialogTitleEdit(dialog.name)}
          </DialogTitle>
          <DialogContent>
            <TextField
              autoFocus
              margin="dense"
              label={contentPhaseC.templates.nameLabel}
              fullWidth
              value={dialog.name}
              onChange={(e) => setDialog({ ...dialog, name: e.target.value })}
              disabled={saving || !dialog.isNew}
            />
            {dialog.rows.map((row, index) => {
              // The row's name (rowName) names its Value field and Remove
              // button; the Variable field, which holds that name, goes by
              // position.
              const position = contentPhaseC.templates.unnamedRow(index + 1)
              const name = rowName(dialog.rows, index)
              return (
                <Box key={index} sx={{ display: 'flex', gap: 1, mt: 1 }}>
                  <TextField
                    margin="dense"
                    size="small"
                    label={contentPhaseC.templates.variableLabel}
                    value={row.variable}
                    onChange={(e) => {
                      const rows = [...dialog.rows]
                      rows[index] = { ...row, variable: e.target.value }
                      setDialog({ ...dialog, rows })
                    }}
                    disabled={saving || row.stored}
                    slotProps={{ htmlInput: { 'aria-label': contentPhaseC.templates.variableLabelFor(position) } }}
                    sx={{ flex: 1 }}
                  />
                  <TextField
                    margin="dense"
                    size="small"
                    label={contentPhaseC.templates.valueLabel}
                    type="password"
                    autoComplete="off"
                    placeholder={row.stored ? contentPhaseC.templates.keepPlaceholder : undefined}
                    value={row.value}
                    onChange={(e) => {
                      const rows = [...dialog.rows]
                      rows[index] = { ...row, value: e.target.value }
                      setDialog({ ...dialog, rows })
                    }}
                    disabled={saving}
                    slotProps={{ htmlInput: { 'aria-label': contentPhaseC.templates.valueLabelFor(name) } }}
                    sx={{ flex: 1 }}
                  />
                  <Button
                    size="small"
                    aria-label={contentPhaseC.templates.removeVariableLabel(name)}
                    onClick={() => setDialog({ ...dialog, rows: dialog.rows.filter((_, i) => i !== index) })}
                    disabled={saving || dialog.rows.length === 1}
                    sx={{ mt: 1 }}
                  >
                    {contentPhaseC.templates.removeVariableButton}
                  </Button>
                </Box>
              )
            })}
            <Button
              size="small"
              onClick={() => setDialog({ ...dialog, rows: [...dialog.rows, { variable: '', value: '', stored: false }] })}
              disabled={saving}
              sx={{ mt: 1 }}
            >
              {contentPhaseC.templates.addVariableButton}
            </Button>
            {!dialog.isNew && (
              <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mt: 1 }}>
                {contentPhaseC.templates.editEmptyNote}
              </Typography>
            )}
            {dialogError && (
              <Alert severity="error" sx={{ mt: 2 }}>
                {dialogError}
              </Alert>
            )}
          </DialogContent>
          <DialogActions>
            <Button onClick={closeTemplateDialog} variant="outlined" disabled={saving}>
              {content.writes.cancelButton}
            </Button>
            <Button onClick={() => void handleSave()} variant="contained" disabled={saving || dialog.name.trim() === ''}>
              {saving ? content.common.loading : contentPhaseC.templates.saveButton}
            </Button>
          </DialogActions>
        </Dialog>
      )}

      {saved && (
        <Alert
          severity="success"
          sx={{ mt: 2 }}
          onClose={() => setSaved(false)}
          closeText={contentPhaseC.templates.savedNoteCloseLabel}
        >
          {contentPhaseC.templates.savedNote}
        </Alert>
      )}

      {push && (
        <Dialog open maxWidth="xs" fullWidth onClose={closePush}>
          <DialogTitle>{contentPhaseC.templates.pushDialogTitle(push.template)}</DialogTitle>
          <DialogContent>
            <TextField
              autoFocus
              margin="dense"
              label={contentPhaseC.templates.pushTagsLabel}
              fullWidth
              value={push.tags}
              onChange={(e) => setPush({ ...push, tags: e.target.value })}
              disabled={push.running}
            />
            {push.error && (
              <Alert severity="error" sx={{ mt: 2 }}>
                {contentPhaseC.templates.pushError}: {push.error}
              </Alert>
            )}
            {push.results && (
              <Box sx={{ mt: 2 }}>
                <Typography variant="subtitle2">{contentPhaseC.templates.pushResultsTitle}</Typography>
                {/* The hub answers with no results when no machine has the tags. */}
                {push.results.length === 0 ? (
                  <Typography variant="body2">{contentPhaseC.templates.pushNoMachines}</Typography>
                ) : (
                  <Box sx={{ display: 'flex', flexDirection: 'column', gap: 0.5 }}>
                    {push.results.map((result) => (
                      <Typography key={result.machine} variant="body2">
                        {result.ok
                          ? contentPhaseC.templates.pushResultOk(result.machine)
                          : result.skipped
                            ? contentPhaseC.templates.pushResultSkipped(result.machine, result.reason ?? 'offline')
                            : contentPhaseC.templates.pushResultError(result.machine, result.error ?? 'error')}
                      </Typography>
                    ))}
                  </Box>
                )}
              </Box>
            )}
          </DialogContent>
          <DialogActions>
            <Button onClick={closePush} variant="outlined" disabled={push.running}>
              {content.writes.cancelButton}
            </Button>
            <Button
              onClick={() => void handlePush()}
              variant="contained"
              disabled={push.running || push.tags.trim() === ''}
            >
              {push.running ? content.common.loading : contentPhaseC.templates.pushButtonLabel}
            </Button>
          </DialogActions>
        </Dialog>
      )}
    </Box>
  )
}
