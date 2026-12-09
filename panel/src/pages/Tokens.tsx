import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Checkbox,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControlLabel,
  MenuItem,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  TextField,
  Typography,
} from '@mui/material'
import { contentPhaseD, TOKEN_SCOPES } from '../contentPhaseD'
import { content } from '../content'
import { useTokens } from '../hooks/usePhaseD'
import { createToken, revokeToken } from '../api/phaseD'
import type { TokenInfo } from '../api/phaseD'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { ConfirmDialog } from '../components/common/ConfirmDialog'

// '' = no expiry chosen yet. Expiry is REQUIRED (owner decision: no
// never-expiring tokens), so save stays disabled until a preset or a
// valid custom date is picked.
type ExpiryChoice = '' | '30d' | '90d' | '365d' | 'date'

interface CreateDialogState {
  name: string
  scopes: string[]
  expiryChoice: ExpiryChoice
  expiryDate: string
}

export function Tokens() {
  const { tokens, loading, error, refresh } = useTokens()
  const [dialog, setDialog] = useState<CreateDialogState | null>(null)
  const [dialogError, setDialogError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [createdToken, setCreatedToken] = useState<string | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<TokenInfo | null>(null)
  const [revoking, setRevoking] = useState(false)
  const [revokeError, setRevokeError] = useState<string | null>(null)

  const expiryValid =
    dialog !== null &&
    (dialog.expiryChoice === '30d' ||
      dialog.expiryChoice === '90d' ||
      dialog.expiryChoice === '365d' ||
      (dialog.expiryChoice === 'date' && /^\d{4}-\d{2}-\d{2}$/.test(dialog.expiryDate)))
  const canSave = dialog !== null && dialog.name.trim() !== '' && dialog.scopes.length > 0 && expiryValid

  const openDialog = () => {
    setDialogError(null)
    setCreatedToken(null)
    setDialog({ name: '', scopes: ['read'], expiryChoice: '', expiryDate: '' })
  }

  const handleCreate = async () => {
    if (!dialog || !canSave) return
    const expires = dialog.expiryChoice === 'date' ? dialog.expiryDate : dialog.expiryChoice
    setSaving(true)
    setDialogError(null)
    try {
      const res = await createToken({ name: dialog.name.trim(), scopes: dialog.scopes, expires })
      // The plaintext token is returned exactly once and never retained:
      // it lives in state only while this dialog is open and is cleared on
      // close (never stored, never logged).
      setCreatedToken(res.token)
      setSaving(false)
      refresh()
    } catch (err) {
      setSaving(false)
      setDialogError(err instanceof Error ? err.message : String(err))
    }
  }

  const closeDialog = () => {
    setDialog(null)
    setCreatedToken(null)
    setDialogError(null)
  }

  const handleRevokeConfirmed = async (name: string) => {
    setRevoking(true)
    setRevokeError(null)
    try {
      await revokeToken(name)
      setRevoking(false)
      setRevokeTarget(null)
      refresh()
    } catch (err) {
      setRevoking(false)
      setRevokeError(err instanceof Error ? err.message : String(err))
      setRevokeTarget(null)
    }
  }

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Typography variant="h4">{contentPhaseD.tokens.title}</Typography>
        <Box sx={{ flex: 1 }} />
        <Button variant="contained" onClick={openDialog}>
          {contentPhaseD.tokens.createButton}
        </Button>
      </Box>

      {revokeError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => setRevokeError(null)}>
          {contentPhaseD.tokens.revokeError}: {revokeError}
        </Alert>
      )}

      {tokens.length === 0 ? (
        <EmptyState message={contentPhaseD.tokens.empty} />
      ) : (
        <Table size="small">
          <TableHead>
            <TableRow>
              <TableCell>{contentPhaseD.tokens.columnName}</TableCell>
              <TableCell>{contentPhaseD.tokens.columnPrefix}</TableCell>
              <TableCell>{contentPhaseD.tokens.columnScopes}</TableCell>
              <TableCell>{contentPhaseD.tokens.columnCreated}</TableCell>
              <TableCell>{contentPhaseD.tokens.columnExpires}</TableCell>
              <TableCell>{contentPhaseD.tokens.columnLastUsed}</TableCell>
              <TableCell>{contentPhaseD.tokens.columnActions}</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {tokens.map((token) => (
              <TableRow key={token.name}>
                <TableCell>{token.name}</TableCell>
                <TableCell sx={{ fontFamily: '"JetBrains Mono", monospace' }}>{token.prefix}</TableCell>
                <TableCell>
                  <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5 }}>
                    {token.scopes.map((scope) => (
                      <Chip key={scope} label={scope} size="small" variant="outlined" />
                    ))}
                  </Box>
                </TableCell>
                <TableCell>{new Date(token.createdAt).toLocaleDateString()}</TableCell>
                <TableCell>{new Date(token.expiresAt).toLocaleDateString()}</TableCell>
                <TableCell>
                  {token.lastUsedAt
                    ? new Date(token.lastUsedAt).toLocaleString()
                    : contentPhaseD.tokens.lastUsedNever}
                </TableCell>
                <TableCell>
                  <Button size="small" variant="outlined" color="error" onClick={() => setRevokeTarget(token)}>
                    {contentPhaseD.tokens.revokeButton}
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      {dialog && (
        <Dialog open onClose={createdToken ? undefined : closeDialog} maxWidth="xs" fullWidth>
          {createdToken ? (
            <>
              <DialogTitle>{contentPhaseD.tokens.createdTitle}</DialogTitle>
              <DialogContent>
                <Alert severity="warning" sx={{ mb: 2 }}>
                  {contentPhaseD.tokens.createdWarning}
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
                  {createdToken}
                </Box>
                <Button
                  size="small"
                  variant="outlined"
                  sx={{ mt: 1 }}
                  onClick={() => void navigator.clipboard.writeText(createdToken).catch(() => {})}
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
              <DialogTitle>{contentPhaseD.tokens.dialogTitle}</DialogTitle>
              <DialogContent>
                <TextField
                  autoFocus
                  margin="dense"
                  label={contentPhaseD.tokens.nameLabel}
                  fullWidth
                  value={dialog.name}
                  onChange={(e) => setDialog({ ...dialog, name: e.target.value })}
                  disabled={saving}
                />
                <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mt: 2 }}>
                  {contentPhaseD.tokens.scopesLabel}
                </Typography>
                {TOKEN_SCOPES.map((scope) => (
                  <FormControlLabel
                    key={scope}
                    control={
                      <Checkbox
                        checked={dialog.scopes.includes(scope)}
                        onChange={(e) =>
                          setDialog({
                            ...dialog,
                            scopes: e.target.checked
                              ? [...dialog.scopes, scope]
                              : dialog.scopes.filter((s) => s !== scope),
                          })
                        }
                        disabled={saving}
                      />
                    }
                    label={scope}
                  />
                ))}
                <TextField
                  select
                  margin="dense"
                  label={contentPhaseD.tokens.expiryLabel}
                  fullWidth
                  value={dialog.expiryChoice}
                  onChange={(e) => setDialog({ ...dialog, expiryChoice: e.target.value as ExpiryChoice })}
                  disabled={saving}
                >
                  <MenuItem value="30d">{contentPhaseD.tokens.expiry30}</MenuItem>
                  <MenuItem value="90d">{contentPhaseD.tokens.expiry90}</MenuItem>
                  <MenuItem value="365d">{contentPhaseD.tokens.expiry365}</MenuItem>
                  <MenuItem value="date">{contentPhaseD.tokens.expiryDate}</MenuItem>
                </TextField>
                {dialog.expiryChoice === 'date' && (
                  <TextField
                    margin="dense"
                    label={contentPhaseD.tokens.expiryDate}
                    helperText={contentPhaseD.tokens.expiryDateHelper}
                    placeholder="2027-03-01"
                    fullWidth
                    value={dialog.expiryDate}
                    onChange={(e) => setDialog({ ...dialog, expiryDate: e.target.value })}
                    disabled={saving}
                    error={dialog.expiryChoice === 'date' && dialog.expiryDate !== '' && !expiryValid}
                  />
                )}
                {!expiryValid && (
                  <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mt: 1 }}>
                    {contentPhaseD.tokens.expiryRequired}
                  </Typography>
                )}
                {dialogError && (
                  <Alert severity="error" sx={{ mt: 2 }}>
                    {contentPhaseD.tokens.createdError}: {dialogError}
                  </Alert>
                )}
              </DialogContent>
              <DialogActions>
                <Button onClick={closeDialog} variant="outlined" disabled={saving}>
                  {content.writes.cancelButton}
                </Button>
                <Button onClick={() => void handleCreate()} variant="contained" disabled={saving || !canSave}>
                  {saving ? content.common.loading : contentPhaseD.tokens.saveButton}
                </Button>
              </DialogActions>
            </>
          )}
        </Dialog>
      )}

      {revokeTarget && (
        <ConfirmDialog
          open
          title={contentPhaseD.tokens.revokeConfirmTitle(revokeTarget.name)}
          message={contentPhaseD.tokens.revokeConfirmMessage(revokeTarget.name)}
          confirmLabel={contentPhaseD.tokens.revokeButton}
          cancelLabel={content.writes.cancelButton}
          loadingLabel={content.common.loading}
          loading={revoking}
          onClose={() => {
            if (!revoking) setRevokeTarget(null)
          }}
          onConfirm={() => void handleRevokeConfirmed(revokeTarget.name)}
        />
      )}
    </Box>
  )
}
