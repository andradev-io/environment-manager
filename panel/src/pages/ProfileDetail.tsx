import { Fragment, useState } from 'react'
import { Alert, Box, Button, Card, CardContent, Chip, Typography } from '@mui/material'
import { useNavigate, useParams } from 'react-router-dom'
import { content } from '../content'
import { useProfile } from '../hooks/useProfiles'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { RevealDialog } from '../components/common/RevealDialog'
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

              <Box sx={{ display: 'flex', gap: 1, mb: 2 }}>
                <Chip label={content.profileDetail.hostsEntries(instance.hostsEntryCount)} size="small" variant="outlined" />
                {instance.remoteWritten && (
                  <Chip label={content.profileDetail.remoteWritten} size="small" variant="outlined" color="primary" />
                )}
              </Box>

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
                        {!instance.locked && !revealed && (
                          <Button
                            size="small"
                            variant="outlined"
                            onClick={() => setRevealTarget({ machine: instance.machine, variable: varName })}
                          >
                            {content.profileDetail.revealButton}
                          </Button>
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
    </Box>
  )
}

