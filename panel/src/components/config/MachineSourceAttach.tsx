import { useState } from 'react'
import { Alert, Box, Button, Typography } from '@mui/material'
import { contentConfig } from '../../contentConfig'
import type { ConfigFailure } from '../../api/phaseG'
import type { Machine } from '../../api/types'
import { AttachSourceDialog } from './AttachSourceDialog'
import { attachNotice, sourceView } from './sourceView'
import { useLastRefusal } from './useLastRefusal'

interface MachineSourceAttachProps {
  machine: string
  machineState: Pick<Machine, 'online' | 'role' | 'caps' | 'system'>
  // The inventory's envmgrVersion; undefined without an inventory (the
  // machine list's system is read then).
  version: string | undefined
  // onChanged reads the machine again after a successful attach.
  onChanged: () => void
}

// MachineSourceAttach is the machine Profiles tab's "Attach a config-server
// source": for a profile name the admin types (the attach creates a profile
// that does not exist yet). Without the machine's allowance (or online,
// rw, a current envmgr) it shows the banner that says why instead.
export function MachineSourceAttach({ machine, machineState, version, onChanged }: MachineSourceAttachProps) {
  const [open, setOpen] = useState(false)
  const refusal = useLastRefusal({ machine: machineState, version, locked: false })
  const [notice, setNotice] = useState<string[] | null>(null)
  const view = sourceView({ machine: machineState, version, locked: false, lastCode: refusal.lastCode })

  return (
    <Box sx={{ mt: 2 }}>
      {notice && (
        <Alert
          severity="success"
          sx={{ mb: 1 }}
          onClose={() => setNotice(null)}
          closeText={contentConfig.notices.closeLabel}
        >
          {notice.map((line) => (
            <Typography key={line} variant="body2">{line}</Typography>
          ))}
        </Alert>
      )}
      {view.banner && view.banner !== 'locked' ? (
        <Alert severity="info" role="note">{contentConfig.banners[view.banner]}</Alert>
      ) : (
        <Button size="small" variant="outlined" onClick={() => setOpen(true)}>
          {contentConfig.attach.newButton}
        </Button>
      )}
      {open && (
        <AttachSourceDialog
          machine={machine}
          profile={null}
          versionSupport={view.versionSupport}
          onClose={() => setOpen(false)}
          onAttached={(name, answer) => {
            refusal.clear()
            setNotice(attachNotice(name, machine, answer))
            onChanged()
          }}
          onFailed={(failure: ConfigFailure) => refusal.noteFailure(failure.code)}
        />
      )}
    </Box>
  )
}
