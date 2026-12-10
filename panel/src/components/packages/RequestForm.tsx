import { useState } from 'react'
import {
  Alert,
  Box,
  Button,
  Checkbox,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControlLabel,
  FormGroup,
  Tab,
  Tabs,
  TextField,
  Typography,
} from '@mui/material'
import { content } from '../../content'
import {
  MAX_REQUEST_GROUPS,
  MAX_REQUEST_NAMES,
  catalogInfoOf,
  catalogNamesOf,
  isValidSelection,
  optionGroupsOf,
} from '../../api/phaseF'
import type { PackagesOptionsResponse, PackagesSelection } from '../../api/phaseF'
import { isTotpCode } from '../../api/phaseE'
import { contentPhaseF, failureText } from '../../contentPhaseF'
import type { PackagesCreateFlow, PackagesOptionsFlow } from '../../hooks/usePhaseF'

interface RequestFormProps {
  open: boolean
  machine: string
  // allowed: the tab still allows a new request (no banner blocks it).
  allowed: boolean
  options: PackagesOptionsFlow
  create: PackagesCreateFlow
  onSubmit: (selection: PackagesSelection, totpCode: string) => void
  onReload: () => void
  onClose: () => void
}

type FormTab = 'groups' | 'catalog'

// groupsOff says why the package file's groups cannot be asked for: no file,
// an invalid file, someone else's file (it needs a review at the machine),
// or a file without groups. null: they can.
function groupsOff(options: PackagesOptionsResponse): string | null {
  const f = contentPhaseF.form
  const file = options.file
  if (file.found !== true) {
    return f.noFile
  }
  if (file.invalid === true) {
    return f.invalidFile
  }
  if (file.needsReview === true) {
    return f.needsReview
  }
  return optionGroupsOf(options).length === 0 ? f.noGroups : null
}

function toggled(list: readonly string[], name: string, on: boolean): string[] {
  return on ? [...list, name] : list.filter((n) => n !== name)
}

interface ChoiceProps {
  label: string
  checked: boolean
  // full: the request limit is reached, so an unchecked box cannot be added.
  full: boolean
  disabled: boolean
  onChange: (on: boolean) => void
}

function Choice({ label, checked, full, disabled, onChange }: ChoiceProps) {
  return (
    <FormControlLabel
      label={label}
      control={
        <Checkbox
          checked={checked}
          disabled={disabled || (full && !checked)}
          onChange={(e) => onChange(e.target.checked)}
        />
      }
    />
  )
}

// RequestForm asks a machine for packages: groups of its own package file or
// names of its built-in catalog, as the machine listed them (options). It has
// no free-text input but the TOTP code and the catalog filter, which only
// narrows the list on screen: a request can only name what the machine
// offered. Mount it anew for each request (key).
export function RequestForm({ open, machine, allowed, options, create, onSubmit, onReload, onClose }: RequestFormProps) {
  const [tab, setTab] = useState<FormTab>('groups')
  const [groups, setGroups] = useState<string[]>([])
  const [names, setNames] = useState<string[]>([])
  const [filter, setFilter] = useState('')
  const [totpCode, setTotpCode] = useState('')
  const f = contentPhaseF.form

  const answer = options.options
  const off = answer ? groupsOff(answer) : null
  const activeTab: FormTab = off !== null ? 'catalog' : tab
  const offeredGroups = optionGroupsOf(answer)
  const catalog = catalogNamesOf(answer)
  const catalogInfo = catalogInfoOf(answer)
  // Only what the machine offers now is counted and asked for: a box checked
  // before the options were loaded again may name what it no longer offers.
  const chosenGroups = groups.filter((g) => offeredGroups.some((o) => o.name === g))
  const chosenNames = names.filter((n) => catalog.includes(n))
  const selection: PackagesSelection = activeTab === 'groups'
    ? { kind: 'groups', names: chosenGroups }
    : { kind: 'names', names: chosenNames }
  const valid = answer !== null && isValidSelection(selection)
  const busy = create.running || options.loading
  const canSubmit = allowed && valid && isTotpCode(totpCode) && !busy

  const needle = filter.trim().toLowerCase()
  const shownNames = needle === '' ? catalog : catalog.filter((n) => n.includes(needle))
  const groupsFull = chosenGroups.length >= MAX_REQUEST_GROUPS
  const namesFull = chosenNames.length >= MAX_REQUEST_NAMES

  // A code is good for one attempt: the hub claims its time step before any
  // work, so the field is cleared at once.
  const submit = () => {
    const code = totpCode
    setTotpCode('')
    onSubmit(selection, code)
  }

  return (
    <Dialog open={open} onClose={create.running ? undefined : onClose} maxWidth="sm" fullWidth aria-labelledby="packages-form-title">
      <DialogTitle id="packages-form-title">{f.title(machine)}</DialogTitle>
      <DialogContent sx={{ display: 'grid', gap: 1.5 }}>
        {options.loading && <Typography variant="body2" color="text.secondary">{content.common.loading}</Typography>}
        {options.failure && (
          <Alert
            severity="error"
            action={<Button size="small" color="inherit" onClick={onReload}>{f.reload}</Button>}
          >
            {failureText(options.failure, 'options')}
          </Alert>
        )}
        {answer && (
          <>
            <Tabs value={activeTab} onChange={(_, v: FormTab) => setTab(v)} variant="scrollable">
              <Tab
                value="groups"
                label={f.tabGroups}
                disabled={off !== null || busy}
                id="packages-tab-groups"
                aria-controls="packages-panel-groups"
              />
              <Tab
                value="catalog"
                label={f.tabCatalog}
                disabled={busy}
                id="packages-tab-catalog"
                aria-controls="packages-panel-catalog"
              />
            </Tabs>
            {off !== null && <Alert severity="info">{`${f.groupsOff} ${off}`}</Alert>}

            {activeTab === 'groups' ? (
              <Box role="tabpanel" id="packages-panel-groups" aria-labelledby="packages-tab-groups">
                <Typography variant="caption" color="text.secondary">
                  {f.groupsCount(chosenGroups.length)}{groupsFull ? ` ${f.atLimit}` : ''}
                </Typography>
                <FormGroup>
                  {offeredGroups.map((g) => (
                    <Choice
                      key={g.name}
                      label={f.groupLabel(g.name, g.items)}
                      checked={groups.includes(g.name)}
                      full={groupsFull}
                      disabled={busy}
                      onChange={(on) => setGroups(toggled(groups, g.name, on))}
                    />
                  ))}
                </FormGroup>
              </Box>
            ) : (
              <Box role="tabpanel" id="packages-panel-catalog" aria-labelledby="packages-tab-catalog" sx={{ display: 'grid', gap: 1 }}>
                {catalogInfo !== null && (
                  <Typography variant="caption" color="text.secondary">
                    {f.catalogInfo(catalogInfo.id, catalogInfo.revision)}
                  </Typography>
                )}
                <TextField
                  size="small"
                  type="search"
                  label={f.filterLabel}
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  disabled={busy}
                  slotProps={{ htmlInput: { maxLength: 64, autoComplete: 'off' } }}
                />
                <Typography variant="caption" color="text.secondary">
                  {f.namesCount(chosenNames.length)}{namesFull ? ` ${f.atLimit}` : ''}
                </Typography>
                {catalog.length === 0 && <Typography variant="body2">{f.noNames}</Typography>}
                {catalog.length > 0 && shownNames.length === 0 && <Typography variant="body2">{f.noMatch}</Typography>}
                <FormGroup sx={{ maxHeight: 280, overflowY: 'auto', flexWrap: 'nowrap' }}>
                  {shownNames.map((n) => (
                    <Choice
                      key={n}
                      label={n}
                      checked={names.includes(n)}
                      full={namesFull}
                      disabled={busy}
                      onChange={(on) => setNames(toggled(names, n, on))}
                    />
                  ))}
                </FormGroup>
              </Box>
            )}

            <Typography variant="caption" color="text.secondary">{f.oneList}</Typography>
            <Typography variant="body2">{valid ? f.asksFor(selection) : f.chooseFirst}</Typography>
            <TextField
              size="small"
              label={content.reveal.totpLabel}
              value={totpCode}
              onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
              disabled={busy}
              helperText={f.totpHelper}
              slotProps={{ htmlInput: { inputMode: 'numeric', autoComplete: 'one-time-code' } }}
              sx={{ maxWidth: 220 }}
            />
          </>
        )}
        {create.failure && <Alert severity="error">{failureText(create.failure)}</Alert>}
        <Typography variant="body2" sx={{ fontWeight: 700 }}>{f.notice}</Typography>
      </DialogContent>
      <DialogActions>
        <Button variant="outlined" onClick={onClose} disabled={create.running}>{f.close}</Button>
        <Button variant="contained" onClick={submit} disabled={!canSubmit}>{f.submit}</Button>
      </DialogActions>
    </Dialog>
  )
}
