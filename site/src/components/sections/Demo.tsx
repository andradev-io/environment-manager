import Box from '@mui/material/Box'
import Chip from '@mui/material/Chip'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { DEMOS, LANGS } from '../../content'
import { ChapterVideo } from '../common/ChapterVideo'
import { useLang } from '../../lang'

/** The recorded walkthroughs: the main one, then the optional config server one, in the page language. */
export function Demo() {
  const { lang, t } = useLang()
  const htmlLang = LANGS.find((l) => l.id === lang)?.htmlLang ?? 'en'
  const main = DEMOS.main[lang]
  const config = DEMOS.configServer[lang]

  return (
    <Box component="section" id="demo" sx={{ py: 5, scrollMarginTop: 64 }}>
      <Stack sx={{ gap: 2, maxWidth: 960, mx: 'auto' }}>
        <Typography variant="h3" sx={{ fontSize: 28 }}>{t.demoTitle}</Typography>
        <Typography color="text.secondary" sx={{ fontSize: 14.5, maxWidth: '68ch' }}>
          {t.demoBody}
        </Typography>
        <ChapterVideo key={main.video} recording={main} lang={htmlLang} title={t.demoMain} />

        <Stack sx={{ gap: 2, width: '100%', maxWidth: 720, mx: 'auto', mt: 3, pt: 3, borderTop: 1, borderColor: 'divider' }}>
          <Stack direction="row" sx={{ gap: 1.5, alignItems: 'center', flexWrap: 'wrap' }}>
            <Typography variant="h4" component="h3" sx={{ fontSize: 18 }}>{t.configTitle}</Typography>
            <Chip label={t.optional} size="small" variant="outlined" />
          </Stack>
          <Typography color="text.secondary" sx={{ fontSize: 14 }}>
            {t.configBody}
          </Typography>
          <ChapterVideo key={config.video} recording={config} lang={htmlLang} title={t.demoConfig} />
        </Stack>
      </Stack>
    </Box>
  )
}
