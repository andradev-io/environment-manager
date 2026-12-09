import { useState } from 'react'
import {
  Box,
  Button,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  TextField,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import { contentPhaseC } from '../../contentPhaseC'
import { setTags as saveTags } from '../../api/phasec'

interface TagsEditorProps {
  open: boolean
  machine: string
  initialTags: string[]
  onClose: () => void
  onSaved?: () => void
}

// One machine's tag editor: chips + add/remove, saved with a single setTags
// call that replaces the machine's whole tag set. The parent mounts it fresh
// (conditionally, keyed by machine), so state is seeded from props at mount
// and no reset effect is needed.
export function TagsEditor({ open, machine, initialTags, onClose, onSaved }: TagsEditorProps) {
  const [tags, setTags] = useState<string[]>(initialTags)
  const [newTag, setNewTag] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)

  const addTag = () => {
    const tag = newTag.trim()
    if (tag === '' || tags.includes(tag)) {
      setNewTag('')
      return
    }
    if (tags.length >= 8) {
      setError(contentPhaseC.tags.maxTags)
      return
    }
    setError(null)
    setTags((prev) => [...prev, tag])
    setNewTag('')
  }

  const removeTag = (tag: string) => {
    setError(null)
    setTags((prev) => prev.filter((t) => t !== tag))
  }

  // handleSave tells the page once per successful save, from here and never
  // from the render body (a side effect there re-runs on every render), so
  // the page's tag list follows the save.
  const handleSave = async () => {
    setLoading(true)
    setError(null)
    setSaved(false)
    try {
      await saveTags(machine, tags)
      setSaved(true)
      setLoading(false)
      onSaved?.()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
      setLoading(false)
    }
  }

  // handleClose does nothing while a save runs (Cancel, Escape, the
  // backdrop): closing then would hide whether the tags were saved, and the
  // page's tag list, which seeds the next edit, would miss the save.
  const handleClose = () => {
    if (loading) {
      return
    }
    setNewTag('')
    setError(null)
    setSaved(false)
    onClose()
  }

  return (
    <Dialog open={open} onClose={handleClose} maxWidth="xs" fullWidth>
      <DialogTitle>{contentPhaseC.tags.editorTitle(machine)}</DialogTitle>
      <DialogContent>
        <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5, mb: 2, mt: 1, minHeight: 32 }}>
          {tags.length === 0 ? (
            <Typography variant="body2" color="text.secondary">
              {contentPhaseC.tags.tagsLabel}: —
            </Typography>
          ) : (
            tags.map((tag) => (
              <Chip
                key={tag}
                label={tag}
                size="small"
                variant="outlined"
                onDelete={() => removeTag(tag)}
                disabled={loading}
              />
            ))
          )}
        </Box>
        <Box sx={{ display: 'flex', gap: 1, alignItems: 'center' }}>
          <TextField
            autoFocus
            margin="dense"
            size="small"
            label={contentPhaseC.tags.newTagLabel}
            value={newTag}
            onChange={(e) => setNewTag(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                addTag()
              }
            }}
            disabled={loading}
            fullWidth
          />
          <Button onClick={addTag} variant="outlined" disabled={loading || tags.length >= 8}>
            {contentPhaseC.tags.addButton}
          </Button>
        </Box>
        {error && (
          <Typography variant="body2" color="error" sx={{ mt: 2 }}>
            {error}
          </Typography>
        )}
        {saved && (
          <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>
            {contentPhaseC.tags.savedNote}
          </Typography>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={handleClose} variant="outlined" disabled={loading}>
          {contentPhaseC.tags.cancelButton}
        </Button>
        <Button onClick={() => void handleSave()} variant="contained" disabled={loading}>
          {loading ? content.common.loading : contentPhaseC.tags.saveButton}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
