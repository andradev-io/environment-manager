import { Fragment, useEffect, useState } from 'react'
import { Alert, Box, Button, Card, CardContent, Chip, Typography } from '@mui/material'
import { useNavigate, useParams } from 'react-router-dom'
import { content } from '../content'
import { useProfile } from '../hooks/useProfiles'
import { useMachines } from '../hooks/useMachines'
import { unsetProfileVariable, deleteProfile } from '../api/client'
import { LoadingState } from '../components/common/LoadingState'
import { ErrorState } from '../components/common/ErrorState'
import { EmptyState } from '../components/common/EmptyState'
import { RevealDialog } from '../components/common/RevealDialog'
import { ConfirmDialog } from '../components/common/ConfirmDialog'
import { SetVariableDialog } from '../components/common/SetVariableDialog'
import { statusColors } from '../theme'
import { contentConfig } from '../contentConfig'
import { SourceBadge } from '../components/config/SourceBadge'
import { SourceCard } from '../components/config/SourceCard'
import { RemoteNamesTable } from '../components/config/RemoteNamesTable'
import type { Machine } from '../api/types'

interface RevealTarget {
  machine: string
  variable: string
}

// A revealed value is masked again this long (two minutes) after its own
// reveal, so it does not stay on an unattended screen or past the session's
// idle timeout. The Reveal dialog closes after the same time.
export const REVEAL_VISIBLE_MS = 120_000

// revealKey names one revealed value: profile, machine and variable.
function revealKey(profile: string, machine: string, variable: string): string {
  return JSON.stringify([profile, machine, variable])
}

interface RevealedValue {
  value: string
  // expiresAt is when the value is masked again (a Date.now() time).
  expiresAt: number
}

function withoutKey<T>(values: Record<string, T>, key: string): Record<string, T> {
  const next = { ...values }
  delete next[key]
  return next
}

// withoutExpired keeps the values whose time has not come yet. It returns a
// new map even when none expired, so the timer that calls it is set again
// for the rest (a timer may fire a little early).
function withoutExpired(values: Record<string, RevealedValue>, now: number): Record<string, RevealedValue> {
  return Object.fromEntries(Object.entries(values).filter(([, revealed]) => revealed.expiresAt > now))
}

function withItem(items: ReadonlySet<string>, item: string): ReadonlySet<string> {
  return new Set(items).add(item)
}

function withoutItem(items: ReadonlySet<string>, item: string): ReadonlySet<string> {
  const next = new Set(items)
  next.delete(item)
  return next
}

export function ProfileDetail() {
  const { name = '' } = useParams<{ name: string }>()
  const navigate = useNavigate()
  // profile shows every write the hub confirmed at once (noteWrite), before
  // the machine's new inventory reaches the hub.
  const { profile, loading, error, refresh, noteWrite, forgetWrites } = useProfile(name)
  // The machines' state (online, role, allowances, version) decides what
  // each config-server source card offers.
  const machines = useMachines()
  const [revealTarget, setRevealTarget] = useState<RevealTarget | null>(null)
  // Revealed values live only here, keyed by revealKey; they are dropped on
  // Hide, after any write and REVEAL_VISIBLE_MS after their own reveal.
  const [revealedValues, setRevealedValues] = useState<Record<string, RevealedValue>>({})
  const [setTarget, setSetTarget] = useState<RevealTarget | null>(null)
  const [writeError, setWriteError] = useState<string | null>(null)
  // writeNotice says what the last successful set, unset or delete wrote.
  // Every write clears writeError and writeNotice first.
  const [writeNotice, setWriteNotice] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  // unsetting holds the revealKey of every unset on its way: each Unset
  // button stays off until its own write is answered.
  const [unsetting, setUnsetting] = useState<ReadonlySet<string>>(new Set())

  // One timer, for the value whose time comes first, set again whenever the
  // values change. Each value keeps its own expiry, so a later reveal or a
  // Hide never keeps an earlier value on screen longer.
  useEffect(() => {
    const expiries = Object.values(revealedValues).map((revealed) => revealed.expiresAt)
    if (expiries.length === 0) {
      return
    }
    const timer = window.setTimeout(
      () => setRevealedValues((prev) => withoutExpired(prev, Date.now())),
      Math.max(0, Math.min(...expiries) - Date.now()),
    )
    return () => window.clearTimeout(timer)
  }, [revealedValues])

  if (loading) return <LoadingState />
  if (error) return <ErrorState message={error} onRetry={refresh} />
  if (!profile) return <EmptyState message="Profile not found" />

  const instances = profile.instances ?? []
  const isLocked = instances.some((i) => i.locked)

  // machineState is undefined while the machine list loads and null when it
  // failed or does not name the machine: a source card then offers nothing.
  const machineState = (machine: string): Machine | null | undefined => {
    if (machines.loading) return undefined
    if (machines.error) return null
    return machines.machines.find((m) => m.name === machine) ?? null
  }

  // handleSourceChanged shows what an attach or detach said and reads the
  // profile and the machines again.
  const handleSourceChanged = (notice: string[]) => {
    setWriteError(null)
    setWriteNotice(notice.join(' '))
    afterWrite()
    machines.refresh()
  }

  // afterWrite drops every revealed value (it may be stale now) and reloads
  // the profile from the hub.
  const afterWrite = () => {
    setRevealedValues({})
    refresh()
  }

  const handleRevealed = (value: string) => {
    if (revealTarget) {
      const key = revealKey(profile.name, revealTarget.machine, revealTarget.variable)
      const expiresAt = Date.now() + REVEAL_VISIBLE_MS
      setRevealedValues((prev) => ({ ...prev, [key]: { value, expiresAt } }))
    }
  }

  // clearWriteMessages takes the last write's error or notice off the page
  // when another write starts.
  const clearWriteMessages = () => {
    setWriteError(null)
    setWriteNotice(null)
  }

  const openSetDialog = (machine: string) => {
    clearWriteMessages()
    setSetTarget({ machine, variable: '' })
  }

  // handleSetApplied closes the Set variable dialog after a successful write,
  // so the typed value leaves the page, shows the variable on its machine and
  // says what was set. An error that showed up while the dialog was open
  // (from an unset started before it) stays. The reload comes from
  // handleSetSettled, which follows every attempt.
  const handleSetApplied = (machine: string, variable: string) => {
    setSetTarget(null)
    noteWrite({ kind: 'set', profile: profile.name, machine, variable })
    setWriteNotice(content.writes.setApplied(variable, machine))
  }

  // A failed write (a relay timeout) may or may not have changed the
  // machine: nothing is laid over what the hub reads for it, and the page
  // reads the profile again, as after every write.
  const handleSetSettled = (machine: string, variable: string, applied: boolean) => {
    if (!applied) {
      forgetWrites(profile.name, machine, variable)
    }
    afterWrite()
  }

  const handleUnset = async (machine: string, variable: string) => {
    const key = revealKey(profile.name, machine, variable)
    clearWriteMessages()
    setUnsetting((prev) => withItem(prev, key))
    try {
      await unsetProfileVariable(profile.name, machine, variable)
      noteWrite({ kind: 'unset', profile: profile.name, machine, variable })
      setWriteNotice(content.writes.unsetApplied(variable, machine))
    } catch (err) {
      forgetWrites(profile.name, machine, variable)
      setWriteError(err instanceof Error ? err.message : String(err))
    } finally {
      // Even a failed write (a relay timeout) may have changed the value.
      setUnsetting((prev) => withoutItem(prev, key))
      afterWrite()
    }
  }

  const handleDeleteConfirmed = async (machine: string) => {
    clearWriteMessages()
    setDeleting(true)
    try {
      await deleteProfile(profile.name, machine)
      noteWrite({ kind: 'delete', profile: profile.name, machine })
      setWriteNotice(content.writes.deleteApplied(profile.name, machine))
    } catch (err) {
      forgetWrites(profile.name, machine)
      setWriteError(err instanceof Error ? err.message : String(err))
    } finally {
      setDeleting(false)
      setDeleteTarget(null)
      afterWrite()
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

      {/* Two writes at once (unsets on two variables) can leave an error
          and a notice together: their close buttons have names of their own. */}
      {writeError && (
        <Alert
          severity="error"
          sx={{ mb: 2 }}
          onClose={() => setWriteError(null)}
          closeText={content.writes.errorCloseLabel}
        >
          {writeError}
        </Alert>
      )}

      {writeNotice && (
        <Alert
          severity="success"
          sx={{ mb: 2 }}
          onClose={() => setWriteNotice(null)}
          closeText={content.writes.noticeCloseLabel}
        >
          {writeNotice}
        </Alert>
      )}

      {instances.length === 0 && <EmptyState message={content.profileDetail.noInstances(profile.name)} />}

      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
        {instances.map((instance) => {
          const varNames = instance.varNames ?? []
          return (
            <Card key={instance.machine}>
              <CardContent>
                <Box sx={{ display: 'flex', alignItems: 'center', gap: 1.5, flexWrap: 'wrap', mb: 1 }}>
                  <Typography variant="h6">{instance.machine}</Typography>
                  <SourceBadge config={instance.config} configInvalid={instance.configInvalid} />
                </Box>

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
                        aria-label={content.writes.setLabel(instance.machine)}
                        onClick={() => openSetDialog(instance.machine)}
                      >
                        {content.writes.setButton}
                      </Button>
                      <Button
                        size="small"
                        variant="outlined"
                        color="error"
                        aria-label={content.writes.deleteLabel(instance.machine)}
                        onClick={() => setDeleteTarget(instance.machine)}
                      >
                        {content.writes.deleteButton}
                      </Button>
                    </>
                  )}
                </Box>

                <SourceCard
                  profile={profile.name}
                  machine={instance.machine}
                  config={instance.config}
                  configInvalid={instance.configInvalid}
                  locked={instance.locked}
                  machineState={machineState(instance.machine)}
                  onChanged={handleSourceChanged}
                />

                {instance.config && (
                  <Typography variant="subtitle2" component="h3" gutterBottom>{contentConfig.variables.local}</Typography>
                )}
                {varNames.length > 0 ? (
                  <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr auto', gap: 1, alignItems: 'center' }}>
                    {varNames.map((varName) => {
                      const key = revealKey(profile.name, instance.machine, varName)
                      const revealed = revealedValues[key]?.value
                      // An empty string is a revealed value too.
                      const isRevealed = revealed !== undefined

                      return (
                        <Fragment key={varName}>
                          <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace' }}>
                            {varName}
                          </Typography>
                          <Typography
                            variant="body2"
                            sx={{
                              fontFamily: '"JetBrains Mono", monospace',
                              color: isRevealed ? 'text.primary' : 'text.secondary',
                              wordBreak: 'break-all',
                            }}
                          >
                            = {isRevealed ? (revealed === '' ? <em>{content.profileDetail.emptyValue}</em> : revealed) : content.profileDetail.maskedValue}
                          </Typography>
                          {!instance.locked && (
                            <Box sx={{ display: 'flex', gap: 1 }}>
                              {isRevealed ? (
                                <Button
                                  size="small"
                                  variant="outlined"
                                  aria-label={content.profileDetail.hideLabel(varName, instance.machine)}
                                  onClick={() => setRevealedValues((prev) => withoutKey(prev, key))}
                                >
                                  {content.profileDetail.hideButton}
                                </Button>
                              ) : (
                                <Button
                                  size="small"
                                  variant="outlined"
                                  aria-label={content.profileDetail.revealLabel(varName, instance.machine)}
                                  onClick={() => setRevealTarget({ machine: instance.machine, variable: varName })}
                                >
                                  {content.profileDetail.revealButton}
                                </Button>
                              )}
                              <Button
                                size="small"
                                variant="outlined"
                                aria-label={content.writes.unsetLabel(varName, instance.machine)}
                                onClick={() => void handleUnset(instance.machine, varName)}
                                disabled={unsetting.has(key)}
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
                  <Typography variant="body2" color="text.secondary">{content.profileDetail.noVariables}</Typography>
                )}

                {instance.config && !instance.locked && (
                  <Box sx={{ mt: 2 }}>
                    <Typography variant="subtitle2" component="h3" gutterBottom>{contentConfig.variables.remote}</Typography>
                    <RemoteNamesTable profile={profile.name} machine={instance.machine} config={instance.config} varNames={varNames} />
                  </Box>
                )}
              </CardContent>
            </Card>
          )
        })}
      </Box>

      {revealTarget && (
        <RevealDialog
          open={!!revealTarget}
          profile={profile.name}
          machine={revealTarget.machine}
          variable={revealTarget.variable}
          visibleMs={REVEAL_VISIBLE_MS}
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
          // A successful write closes the dialog; a failed one keeps it open
          // with its error and the typed value, for another try.
          onApplied={(variable) => handleSetApplied(setTarget.machine, variable)}
          // After every attempt, failed ones too, like unset and delete: even
          // a failed write (a relay timeout) may have changed the value.
          onSettled={(variable, applied) => handleSetSettled(setTarget.machine, variable, applied)}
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
