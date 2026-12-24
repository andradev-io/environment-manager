import { MenuItem, TextField, Typography } from '@mui/material'
import { contentConfig } from '../../contentConfig'
import { contentConfigServers } from '../../contentConfigServers'
import { PLAIN_FIELD } from './plainField'
import { OTHER } from './serverChoice'
import type { ServerChoice } from './serverChoice'

// ServerField is the server of the attach dialog: a list of the saved
// servers when there are any, and the URL field for any other server. The
// list always shows the URL that will be sent, not only its name.
export function ServerField({ choice, disabled }: { choice: ServerChoice; disabled: boolean }) {
  const t = contentConfigServers.picker
  const { servers, picked } = choice
  return (
    <>
      {servers.length > 0 && (
        <TextField
          select
          margin="dense"
          fullWidth
          label={t.label}
          value={picked}
          onChange={(e) => choice.pick(e.target.value)}
          disabled={disabled}
        >
          {servers.map((s) => (
            <MenuItem key={s.name} value={s.name} sx={{ whiteSpace: 'normal', wordBreak: 'break-all' }}>
              {t.option(s.name, s.url)}
            </MenuItem>
          ))}
          <MenuItem value={OTHER}>{t.other}</MenuItem>
        </TextField>
      )}
      {picked === OTHER && (
        <TextField
          margin="dense"
          fullWidth
          label={contentConfig.attach.serverLabel}
          placeholder={contentConfig.attach.serverPlaceholder}
          helperText={choice.loading || choice.failed ? undefined : t.saveTip}
          value={choice.typed}
          onChange={(e) => choice.type(e.target.value)}
          disabled={disabled}
          slotProps={{ htmlInput: { ...PLAIN_FIELD, inputMode: 'url' } }}
        />
      )}
      {choice.failed && (
        <Typography variant="caption" color="text.secondary">
          {t.loadFailed}
        </Typography>
      )}
    </>
  )
}
