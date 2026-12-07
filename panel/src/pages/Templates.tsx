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
import type { FanoutResult } from '../api/phasec'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'

interface VarRow {
  variable: string
  value: string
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
    setDialog({ name: '', isNew: true, rows: [{ variable: '', value: '' }] })
  }

  const openEdit = (name: string, varNames: string[]) => {
    setDialogError(null)
    setSaved(false)
    // Values are never echoed back by the API: the edit dialog starts with
    // the variable NAMES only and empty values.
    setDialog({ name, isNew: false, rows: varNames.map((v) => ({ variable: v, value: '' })) })
  }

  const handleSave = async () => {
    if (!dialog) return
    const name = dialog.name.trim()
    if (name === '') {
      setDialogError('Name is required')
      return
    }
    const vars: Record<string, string> = {}
    for (const row of dialog.rows) {
      const key = row.variable.trim()
      if (key !== '') {
        // In edit mode an empty value is ambiguous: the API never echoes
        // values back, so an empty field may mean "kept as is" — storing ''
        // would silently overwrite the stored value. The row is excluded
        // (the full-replace PUT removes the variable) and the dialog notes it.
        if (!dialog.isNew && row.value === '') {
          continue
        }
        vars[key] = row.value
      }
    }
    setSaving(true)
    setDialogError(null)
    setSaved(false)
    try {
      await putTemplate(name, vars)
      // Values are typed once and never shown again: clear the form and
      // refresh from the server (which returns names only).
      setSaving(false)
      setSaved(true)
      setDialog(null)
      refresh()
    } catch (err) {
      setSaving(false)
      setDialogError(err instanceof Error ? err.message : String(err))
    }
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
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => setDeleteError(null)}>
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
                  <Button size="small" variant="outlined" onClick={() => openEdit(template.name, template.varNames)}>
                    {contentPhaseC.templates.editButton}
                  </Button>
                  <Button size="small" variant="outlined" onClick={() => openPush(template.name)}>
                    {contentPhaseC.templates.pushButton}
                  </Button>
                  <Button size="small" variant="outlined" color="error" onClick={() => void handleDelete(template.name)}>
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
        <Dialog open onClose={() => setDialog(null)} maxWidth="xs" fullWidth>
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
            {dialog.rows.map((row, index) => (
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
                  disabled={saving}
                  sx={{ flex: 1 }}
                />
                <TextField
                  margin="dense"
                  size="small"
                  label={contentPhaseC.templates.valueLabel}
                  type="password"
                  autoComplete="off"
                  value={row.value}
                  onChange={(e) => {
                    const rows = [...dialog.rows]
                    rows[index] = { ...row, value: e.target.value }
                    setDialog({ ...dialog, rows })
                  }}
                  disabled={saving}
                  sx={{ flex: 1 }}
                />
                <Button
                  size="small"
                  onClick={() => setDialog({ ...dialog, rows: dialog.rows.filter((_, i) => i !== index) })}
                  disabled={saving || dialog.rows.length === 1}
                  sx={{ mt: 1 }}
                >
                  {contentPhaseC.templates.removeVariableButton}
                </Button>
              </Box>
            ))}
            <Button
              size="small"
              onClick={() => setDialog({ ...dialog, rows: [...dialog.rows, { variable: '', value: '' }] })}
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
            <Button onClick={() => setDialog(null)} variant="outlined" disabled={saving}>
              {content.writes.cancelButton}
            </Button>
            <Button onClick={() => void handleSave()} variant="contained" disabled={saving || dialog.name.trim() === ''}>
              {saving ? content.common.loading : contentPhaseC.templates.saveButton}
            </Button>
          </DialogActions>
        </Dialog>
      )}

      {saved && (
        <Alert severity="success" sx={{ mt: 2 }} onClose={() => setSaved(false)}>
          {contentPhaseC.templates.savedNote}
        </Alert>
      )}

      {push && (
        <Dialog open maxWidth="xs" fullWidth onClose={() => setPush(null)}>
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
              </Box>
            )}
          </DialogContent>
          <DialogActions>
            <Button onClick={() => setPush(null)} variant="outlined">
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
