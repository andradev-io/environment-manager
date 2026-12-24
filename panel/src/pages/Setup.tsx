import { useLayoutEffect, useRef } from 'react'
import type { ReactNode, RefObject } from 'react'
import { Box, Button, Card, CardContent, CircularProgress, Typography } from '@mui/material'
import { content } from '../content'
import { contentSetup } from '../contentSetup'
import { WordmarkText } from '../components/layout/Shell'
import { AccountStage } from '../components/setup/AccountStage'
import { CodeStage } from '../components/setup/CodeStage'
import { CodesStage } from '../components/setup/CodesStage'
import { SetupNotice } from '../components/setup/SetupNotice'
import { VerifyStage } from '../components/setup/VerifyStage'
import { useSetupFlow } from '../components/setup/useSetupFlow'
import type { SetupFlow } from '../components/setup/useSetupFlow'

function StageLoading() {
  return (
    <Box role="status" aria-live="polite" sx={{ display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 2, py: 2 }}>
      <CircularProgress size={24} aria-hidden="true" />
      <Typography>{content.common.loading}</Typography>
    </Box>
  )
}

// stageBody renders the view the flow is in.
function stageBody(flow: SetupFlow): ReactNode {
  const { view, busy, error } = flow
  switch (view.kind) {
    case 'loading':
      return <StageLoading />
    case 'refused':
      return <SetupNotice kind={view.reason} onSignIn={flow.signIn} onRetry={flow.reload} />
    case 'adminExists':
    case 'failed':
      return <SetupNotice kind={view.kind} onSignIn={flow.signIn} onRetry={flow.reload} />
    case 'code':
      return <CodeStage loopback={flow.loopback} sessionEnded={view.sessionEnded} busy={busy} error={error} onStart={flow.start} />
    case 'account':
      return <AccountStage busy={busy} error={error} onSubmit={flow.account} />
    case 'verify':
      return <VerifyStage totp={view.totp} busy={busy} error={error} onVerify={flow.verify} onBack={flow.back} />
    case 'codes':
      return <CodesStage codes={view.codes} busy={busy} error={error} onNewCodes={flow.showNewCodes} onFinish={flow.finish} />
  }
}

// Start over is offered on every stage after the code.
function offersStartOver(kind: SetupFlow['view']['kind']): boolean {
  return kind === 'account' || kind === 'verify' || kind === 'codes'
}

// Stages that move the focus themselves: the code and account stages to
// their first field (autoFocus); the loading state is gone in a moment.
function focusesItself(kind: SetupFlow['view']['kind']): boolean {
  return kind === 'loading' || kind === 'code' || kind === 'account'
}

// useStageFocus moves the focus to the card heading when the page shows a
// stage that does not take it itself, so a stage change never leaves it
// on <body> (where the pressed button was before it went away).
// A layout effect: the focus moves in the same commit that shows the stage,
// not some time after it.
function useStageFocus(kind: SetupFlow['view']['kind'], heading: RefObject<HTMLHeadingElement | null>) {
  useLayoutEffect(() => {
    if (!focusesItself(kind)) {
      heading.current?.focus()
    }
  }, [kind, heading])
}

// Setup is the first-run admin setup page (phase G, G4), in the login
// card's style: code, account, TOTP proof, recovery codes.
export function Setup() {
  const flow = useSetupFlow()
  const heading = useRef<HTMLHeadingElement>(null)
  useStageFocus(flow.view.kind, heading)

  return (
    <Box
      sx={{
        minHeight: '100vh',
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        bgcolor: 'background.default',
        p: 2,
      }}
    >
      <Typography component="h1" sx={{ fontSize: '1.75rem', fontWeight: 800, letterSpacing: '-0.01em', mb: 3 }}>
        <WordmarkText />
      </Typography>
      <Card sx={{ width: '100%', maxWidth: 400, bgcolor: 'background.paper' }}>
        <CardContent sx={{ p: 4, '&:last-child': { pb: 4 } }}>
          <Typography ref={heading} component="h2" variant="h6" tabIndex={-1} sx={{ mb: 2 }}>
            {contentSetup.title}
          </Typography>
          {stageBody(flow)}
          {offersStartOver(flow.view.kind) && (
            <Box sx={{ mt: 2, textAlign: 'center' }}>
              <Button variant="text" size="small" color="inherit" onClick={flow.startOver} disabled={flow.busy} sx={{ opacity: 0.8 }}>
                {contentSetup.startOver}
              </Button>
            </Box>
          )}
        </CardContent>
      </Card>
    </Box>
  )
}
