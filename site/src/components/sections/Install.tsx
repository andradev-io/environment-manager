import Box from '@mui/material/Box'
import Stack from '@mui/material/Stack'
import ToggleButton from '@mui/material/ToggleButton'
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup'
import Typography from '@mui/material/Typography'
import { useState } from 'react'
import { INSTALL_TABS, detectInstall } from '../../content'
import type { InstallId } from '../../content'
import { CodeBlock } from '../common/CodeBlock'
import { useLang } from '../../lang'

/** Install commands per platform; the tab matching the visitor's OS is preselected. */
export function Install() {
  const { t } = useLang()
  const [id, setId] = useState<InstallId>(() => detectInstall(navigator.userAgent))
  const tab = INSTALL_TABS.find((p) => p.id === id) ?? INSTALL_TABS[0]
  return (
    <Box component="section" id="install" sx={{ py: 5, scrollMarginTop: 64 }}>
      <Stack sx={{ gap: 2, maxWidth: 780, mx: 'auto' }}>
        <Typography variant="h3" sx={{ fontSize: 28 }}>{t.installTitle}</Typography>
        <Typography color="text.secondary" sx={{ fontSize: 14.5 }}>
          {t.installBody}
        </Typography>
        <ToggleButtonGroup exclusive size="small" value={id} onChange={(_, v: InstallId | null) => v && setId(v)} aria-label={t.platform}>
          {INSTALL_TABS.map((p) => (
            <ToggleButton key={p.id} value={p.id}>{p.id === 'source' ? t.fromSource : p.label}</ToggleButton>
          ))}
        </ToggleButtonGroup>
        <CodeBlock>{tab.command}</CodeBlock>
        <Typography variant="caption" color="text.secondary">
          {t.installed}
        </Typography>
      </Stack>
    </Box>
  )
}
