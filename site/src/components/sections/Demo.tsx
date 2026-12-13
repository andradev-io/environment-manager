import Box from '@mui/material/Box'
import Chip from '@mui/material/Chip'
import Stack from '@mui/material/Stack'
import ToggleButton from '@mui/material/ToggleButton'
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup'
import Typography from '@mui/material/Typography'
import { useState } from 'react'
import { DEMOS, DEMO_LANGS } from '../../content'
import type { DemoLang } from '../../content'
import { ChapterVideo } from '../common/ChapterVideo'

/** The recorded walkthroughs: the main one, then the optional config server one, in the chosen language. */
export function Demo() {
  const [lang, setLang] = useState<DemoLang>('en')
  const htmlLang = DEMO_LANGS.find((l) => l.id === lang)?.htmlLang ?? 'en'
  const main = DEMOS.main[lang]
  const config = DEMOS.configServer[lang]

  return (
    <Box component="section" id="demo" sx={{ py: 5, scrollMarginTop: 64 }}>
      <Stack sx={{ gap: 2, maxWidth: 960, mx: 'auto' }}>
        <Typography variant="h3" sx={{ fontSize: 28 }}>See it run</Typography>
        <Typography color="text.secondary" sx={{ fontSize: 14.5, maxWidth: '68ch' }}>
          A server and a laptop, recorded from the compose lab in the repository. No sound; every step is captioned.
        </Typography>
        <ToggleButtonGroup
          exclusive
          size="small"
          value={lang}
          onChange={(_, v: DemoLang | null) => v && setLang(v)}
          aria-label="Video language"
          sx={{ alignSelf: 'flex-start' }}
        >
          {DEMO_LANGS.map((l) => (
            <ToggleButton key={l.id} value={l.id} lang={l.htmlLang}>{l.label}</ToggleButton>
          ))}
        </ToggleButtonGroup>
        <ChapterVideo key={main.video} recording={main} lang={htmlLang} title="envmgr walkthrough: a machine joins a server and gets its configuration" />

        <Stack sx={{ gap: 2, width: '100%', maxWidth: 720, mx: 'auto', mt: 3, pt: 3, borderTop: 1, borderColor: 'divider' }}>
          <Stack direction="row" sx={{ gap: 1.5, alignItems: 'center', flexWrap: 'wrap' }}>
            <Typography variant="h4" component="h3" sx={{ fontSize: 18 }}>Config server</Typography>
            <Chip label="Optional" size="small" variant="outlined" />
          </Stack>
          <Typography color="text.secondary" sx={{ fontSize: 14 }}>
            envmgr works without one. If you already run a config server, a profile can read its variables from it.
          </Typography>
          <ChapterVideo key={config.video} recording={config} lang={htmlLang} title="Optional: a profile that reads its variables from a config server" />
        </Stack>
      </Stack>
    </Box>
  )
}
