import { Fragment, useState } from 'react'
import { Alert, Box, Button, Card, CardContent, Chip, Typography } from '@mui/material'
import { useNavigate, useParams } from 'react-router-dom'
import { content } from '../content'
import { useProfile, useProfileWrite } from '../hooks/useProfiles'
import { unsetProfileVariable, deleteProfile } from '../api/client'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { RevealDialog } from '../components/common/RevealDialog'
import { ConfirmDialog } from '../components/common/ConfirmDialog'
import { SetVariableDialog } from '../components/common/SetVariableDialog'
import { statusColors } from '../theme'

interface RevealTarget {
  machine: string
  variable: string
}

export function ProfileDetail() {
  const { name } = useParams<{ name: string }>()
  const navigate = useNavigate()
  const { profile, loading, error, refresh } = useProfile(name || '')
  const [revealTarget, setRevealTarget] = useState<RevealTarget | null>(null)
  const [revealedValues, setRevealedValues] = useState<Record<string, string>>({})
  const [setTarget, setSetTarget] = useState<RevealTarget | null>(null)
  const [writeError, setWriteError] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const writer = useProfileWrite()

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />
  if (!profile) return <EmptyState message="Profile not found" />

  const isLocked = profile.instances.some((i) => i.locked)

  const handleRevealed = (value: string) => {
    if (revealTarget) {
      const key = `${revealTarget.machine}:${revealTarget.variable}`
      setRevealedValues((prev) => ({ ...prev, [key]: value }))
    }
  }

  const handleUnset = async (machine: string, variable: string) => {
    setWriteError(null)
    try {
      await unsetProfileVariable(profile!.name, machine, variable)
      refresh()
    } catch (err) {
      setWriteError(err instanceof Error ? err.message : String(err))
    }
  }

  const handleDeleteConfirmed = async (machine: string) => {
    setWriteError(null)
    setDeleting(true)
    try {
      await deleteProfile(profile!.name, machine)
      refresh()
    } catch (err) {
      setWriteError(err instanceof Error ? err.message : String(err))
    } finally {
      setDeleting(false)
      setDeleteTarget(null)
    }
  }

  return (
    <Box>
      <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mb: 3 }}>
        <Button size="small" onClick={() => navigate('/profiles')}>{content.common.back}</Button>
        <Typography variant="h4">{profile.name}</Typography>
        {isLocked && (
          <Chip
            label="LOCKED"
            size="small"
            sx={{ color: statusColors.locked, borderColor: statusColors.locked }}
            variant="outlined"
          />
        )}
      </Box>

      {isLocked && (
        <Alert severity="warning" sx={{ mb: 3 }}>
          {content.profileDetail.lockedBanner}
        </Alert>
      )}

      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
        {profile.instances.map((instance) => (
          <Card key={instance.machine}>
            <CardContent>
              <Typography variant="h6" gutterBottom>{instance.machine}</Typography>

              <Box sx={{ display: 'flex', gap: 1, mb: 2, flexWrap: 'wrap' }}>
                <Chip label={content.profileDetail.hostsEntries(instance.hostsEntryCount)} size="small" variant="outlined" />
                {instance.remoteWritten && (
                  <Chip label={content.profileDetail.remoteWritten} size="small" variant="outlined" color="primary" />
                )}
                {!instance.locked && (
                  <>
                    <Button
                      size="small"
                      variant="outlined"
                      onClick={() => setSetTarget({ machine: instance.machine, variable: '' })}
                    >
                      {content.writes.setButton}
                    </Button>
                    <Button
                      size="small"
                      variant="outlined"
                      color="error"
                      onClick={() => setDeleteTarget(instance.machine)}
                    >
                      {content.writes.deleteButton}
                    </Button>
                  </>
                )}
              </Box>
              {writeError && (
                <Alert severity="error" sx={{ mb: 2 }} onClose={() => setWriteError(null)}>
                  {writeError}
                </Alert>
              )}

              {instance.varNames.length > 0 ? (
                <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr auto', gap: 1, alignItems: 'center' }}>
                  {instance.varNames.map((varName) => {
                    const key = `${instance.machine}:${varName}`
                    const revealed = revealedValues[key]

                    return (
                      <Fragment key={varName}>
                        <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>
                          {varName}
                        </Typography>
                        <Typography
                          variant="body2"
                          sx={{
                            fontFamily: '"JetBrains Mono", monospace',
                            color: revealed ? 'text.primary' : 'text.secondary',
                          }}
                        >
                          = {revealed || content.profileDetail.maskedValue}
                        </Typography>
                        {!instance.locked && (
                          <Box sx={{ display: 'flex', gap: 1 }}>
                            {!revealed && (
                              <Button
                                size="small"
                                variant="outlined"
                                onClick={() => setRevealTarget({ machine: instance.machine, variable: varName })}
                              >
                                {content.profileDetail.revealButton}
                              </Button>
                            )}
                            <Button
                              size="small"
                              variant="outlined"
                              onClick={() => void handleUnset(instance.machine, varName)}
                              disabled={writer.loading}
                            >
                              {content.writes.unsetButton}
                            </Button>
                          </Box>
                        )}
                      </Fragment>
                    )
                  })}
                </Box>
              ) : (
                <Typography variant="body2" color="text.secondary">No variables</Typography>
              )}
            </CardContent>
          </Card>
        ))}
      </Box>

      {revealTarget && (
        <RevealDialog
          open={!!revealTarget}
          profile={profile.name}
          machine={revealTarget.machine}
          variable={revealTarget.variable}
          onClose={() => setRevealTarget(null)}
          onRevealed={handleRevealed}
        />
      )}

      {setTarget && (
        <SetVariableDialog
          open={!!setTarget}
          profile={profile.name}
          machine={setTarget.machine}
          onClose={() => setSetTarget(null)}
          onApplied={() => refresh()}
        />
      )}

      {deleteTarget && (
        <ConfirmDialog
          open
          title={content.writes.deleteButton}
          message={content.writes.confirmDelete(deleteTarget)}
          confirmLabel={content.writes.deleteButton}
          cancelLabel={content.writes.cancelButton}
          loadingLabel={content.common.loading}
          loading={deleting}
          onClose={() => {
            if (!deleting) setDeleteTarget(null)
          }}
          onConfirm={() => void handleDeleteConfirmed(deleteTarget)}
        />
      )}
    </Box>
  )
}

