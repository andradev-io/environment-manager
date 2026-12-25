import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { AttachSourceDialog } from './AttachSourceDialog'
import { attachAnswer } from './configFixtures'
import { callsTo, deferred, jsonResponse, routeFetch } from '../../test-utils/fetchRoutes'
import type { RouteHandler } from '../../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../../test-utils/uniqueNames'
import { content } from '../../content'
import type { ConfigVersionSupport } from '../../api/phaseG'

const ATTACH = 'PUT /api/v1/machines/laptop/profiles/dev/source'
const NEW_ATTACH = 'PUT /api/v1/machines/laptop/profiles/new.one/source'

const SAVED = 'GET /api/v1/config-servers'
const saved = {
  servers: [
    { name: 'home', url: 'https://home.example', default: true },
    { name: 'work', url: 'https://work.example/cfg', default: false },
  ],
}

function renderDialog(opts: { profile?: string | null; prefill?: { server: string; app: string; env: string }; versionSupport?: ConfigVersionSupport; routes?: Record<string, RouteHandler> } = {}) {
  routeFetch({ [SAVED]: () => jsonResponse({ servers: [] }), ...opts.routes })
  const onClose = vi.fn()
  const onAttached = vi.fn()
  const onFailed = vi.fn()
  render(
    <AttachSourceDialog
      machine="laptop"
      profile={opts.profile === undefined ? 'dev' : opts.profile}
      prefill={opts.prefill}
      versionSupport={opts.versionSupport ?? 'supported'}
      onClose={onClose}
      onAttached={onAttached}
      onFailed={onFailed}
    />,
  )
  return { onClose, onAttached, onFailed }
}

function fill(values: { server?: string; app?: string; env?: string; totp?: string; profile?: string }) {
  if (values.profile !== undefined) fireEvent.change(screen.getByLabelText('Profile'), { target: { value: values.profile } })
  if (values.server !== undefined) fireEvent.change(screen.getByLabelText('Server'), { target: { value: values.server } })
  if (values.app !== undefined) fireEvent.change(screen.getByLabelText('App'), { target: { value: values.app } })
  if (values.env !== undefined) fireEvent.change(screen.getByLabelText('Env'), { target: { value: values.env } })
  if (values.totp !== undefined) fireEvent.change(screen.getByLabelText('TOTP code'), { target: { value: values.totp } })
}

const good = { server: ' https://config.example.com ', app: 'billing', env: 'dev', totp: '123456' }

function submit() {
  fireEvent.click(screen.getByRole('button', { name: 'Attach' }))
}

describe('AttachSourceDialog', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shows its fields and the no-fetch sentence, Attach off until a 6-digit code', () => {
    renderDialog()
    expect(screen.getByText(/^Nothing is fetched now\. The machine uses this source only after someone there accepts the profile/)).toBeInTheDocument()
    expect(screen.getByLabelText('Server')).toHaveAttribute('placeholder', 'https://config.example.com')
    expect(screen.getByLabelText('Server')).toHaveAttribute('spellcheck', 'false')
    expect(screen.getByLabelText('Server')).toHaveAttribute('autocapitalize', 'none')
    expect(screen.getByLabelText('TOTP code')).toHaveAttribute('inputmode', 'numeric')
    expect(screen.getByRole('button', { name: 'Attach' })).toBeDisabled()
    fill({ totp: '12a34b56789' })
    expect(screen.getByLabelText('TOTP code')).toHaveValue('123456')
    expect(screen.getByRole('button', { name: 'Attach' })).toBeEnabled()
    expect(screen.queryByLabelText('Profile')).not.toBeInTheDocument()
    expectUniqueControlNames()
  })

  it('sends the trimmed server, app, env and code once, then closes and reports the answer', async () => {
    const { onClose, onAttached } = renderDialog({ routes: { [ATTACH]: () => jsonResponse(attachAnswer) } })
    fill(good)
    submit()
    await vi.waitFor(() => expect(onAttached).toHaveBeenCalledWith('dev', attachAnswer))
    expect(onClose).toHaveBeenCalled()
    expect(callsTo(ATTACH)).toEqual([{ server: 'https://config.example.com', app: 'billing', env: 'dev', totpCode: '123456' }])
  })

  it.each([
    [{ server: '' }, 'server, app and env are required'],
    [{ server: 'https://bücher.example' }, 'server must use only printable ASCII characters (write an international host name in punycode)'],
    [{ server: 'http://10.0.0.5' }, 'server must be an https URL without user info, query or fragment (plain http only for 127.x.x.x or [::1])'],
    [{ server: "https://a.test$(touch$IFS'x')" }, /^server must be https:\/\/<host>/],
    [{ server: 'http://localhost:9000' }, /^server must be https:\/\/<host>/],
    [{ server: 'https://cfg.example.com/' }, /^server must be https:\/\/<host>/],
    [{ server: 'HTTPS://cfg.example.com' }, /^server must be https:\/\/<host>/],
    [{ server: 'https://cfg.example.com/a/' }, /^server must be https:\/\/<host>/],
    [{ app: '.x' }, "app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit"],
  ])('refuses %j before any request, keeping the code', (change, text) => {
    renderDialog()
    fill({ ...good, ...change })
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent(text)
    expect(callsTo(ATTACH)).toHaveLength(0)
    expect(screen.getByLabelText('TOTP code')).toHaveValue('123456')
  })

  it('keeps the dialog, the source and the session on a wrong code, and clears the spent code', async () => {
    const { onClose } = renderDialog({ routes: { [ATTACH]: () => jsonResponse({ error: 'invalid TOTP code' }, 401) } })
    fill(good)
    submit()
    expect(await screen.findByText(content.totp.invalid)).toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByLabelText('Server')).toHaveValue(good.server)
    expect(screen.getByLabelText('TOTP code')).toHaveValue('')
    expect(window.location.pathname).not.toBe('/login')
  })

  it('says when the re-check is locked', async () => {
    renderDialog({ routes: { [ATTACH]: () => jsonResponse({ error: 'invalid TOTP code' }, 429) } })
    fill(good)
    submit()
    expect(await screen.findByText(content.totp.lockedOut)).toBeInTheDocument()
  })

  it.each([
    [403, 'not_granted', 'config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)'],
    [403, 'read_only', 'agent was enrolled read-only; mutations are refused'],
    [409, 'offline', 'agent is offline'],
    [409, 'busy', 'the machine is busy; try again'],
    [409, 'secret_profile', 'profile has secret references; the panel cannot change it (manage it on the machine)'],
    [409, 'source_local', "this profile's config-server source was set on the machine; the parent cannot replace it"],
    [409, 'unknown_operation', 'This machine runs an older envmgr; update envmgr on this machine to attach config-server sources'],
    [409, 'invalid_request', 'the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules'],
    [500, 'relay_error', 'internal error'],
    [500, undefined, 'internal error'],
    [502, 'config_failed', 'the machine could not change the profile; see the agent log there'],
    [502, 'invalid_answer', 'the machine sent an invalid answer'],
    [504, 'timeout', 'agent did not answer in time'],
  ])('shows %i %s with its fixed text', async (status, code, text) => {
    const { onFailed } = renderDialog({ routes: { [ATTACH]: () => jsonResponse({ error: 'a child text', ...(code ? { code } : {}) }, status) } })
    fill(good)
    submit()
    expect(await screen.findByRole('alert')).toHaveTextContent(text)
    expect(screen.queryByText('a child text')).not.toBeInTheDocument()
    expect(onFailed).toHaveBeenCalledWith(expect.objectContaining({ status, code: code ?? null }))
  })

  it('shows the update text, not the allow command, for a not_granted answer below the minimum', async () => {
    renderDialog({ versionSupport: 'too_old', routes: { [ATTACH]: () => jsonResponse({ error: 'x', code: 'not_granted' }, 403) } })
    fill(good)
    submit()
    expect(await screen.findByRole('alert')).toHaveTextContent('This machine runs an older envmgr')
    expect(screen.queryByText(/agent allow config/)).not.toBeInTheDocument()
  })

  it('cannot be closed or sent twice while the attach runs', async () => {
    const answer = deferred()
    const { onClose } = renderDialog({ routes: { [ATTACH]: answer.handler } })
    fill(good)
    submit()
    expect(screen.getByRole('button', { name: 'Attach' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
    expect(onClose).not.toHaveBeenCalled()
    answer.answer(jsonResponse(attachAnswer))
    await vi.waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(callsTo(ATTACH)).toHaveLength(1)
  })

  it('asks for a profile name when none is given, and checks it first', async () => {
    const { onAttached } = renderDialog({ profile: null, routes: { [NEW_ATTACH]: () => jsonResponse(attachAnswer) } })
    expect(screen.getByRole('dialog')).toHaveTextContent('Attach a config-server source on laptop')
    fill({ ...good, server: '', profile: 'bad name' })
    submit()
    expect(screen.getByRole('alert')).toHaveTextContent('invalid profile name')
    fill({ server: good.server, profile: 'new.one' })
    submit()
    await vi.waitFor(() => expect(onAttached).toHaveBeenCalledWith('new.one', attachAnswer))
  })

  // The list of saved servers. The attach body is the same as for a typed
  // URL: the hub and the machine never see the name.
  const picker = () => screen.findByRole('combobox', { name: 'Config server' })
  const pick = async (option: string) => {
    fireEvent.mouseDown(await picker())
    fireEvent.click(await screen.findByRole('option', { name: option }))
  }

  it('starts on the default saved server, shows its URL and sends that', async () => {
    renderDialog({ routes: { [SAVED]: () => jsonResponse(saved), [ATTACH]: () => jsonResponse(attachAnswer) } })
    expect(await picker()).toHaveTextContent('home (https://home.example)')
    expect(screen.queryByLabelText('Server')).not.toBeInTheDocument()
    expectUniqueControlNames()
    fill({ app: 'billing', env: 'dev', totp: '123456' })
    submit()
    await vi.waitFor(() => expect(callsTo(ATTACH)).toEqual([{ server: 'https://home.example', app: 'billing', env: 'dev', totpCode: '123456' }]))
  })

  it('sends another saved server, or a typed one, once chosen', async () => {
    renderDialog({ routes: { [SAVED]: () => jsonResponse(saved), [ATTACH]: () => jsonResponse({ error: 'x', code: 'busy' }, 409) } })
    await pick('work (https://work.example/cfg)')
    fill({ app: 'billing', env: 'dev', totp: '123456' })
    submit()
    await vi.waitFor(() => expect(callsTo(ATTACH)).toHaveLength(1))
    await screen.findByRole('alert')
    await pick('Another server')
    fill({ server: 'https://typed.example', totp: '654321' })
    submit()
    await vi.waitFor(() => expect(callsTo(ATTACH)).toHaveLength(2))
    expect(callsTo(ATTACH).map((b) => (b as { server: string }).server)).toEqual(['https://work.example/cfg', 'https://typed.example'])
  })

  it('keeps what was typed when the list arrives late, also after it was cleared', async () => {
    const list = deferred()
    renderDialog({ routes: { [SAVED]: list.handler } })
    fill({ server: 'https://typed.example' })
    list.answer(jsonResponse(saved))
    expect(await picker()).toHaveTextContent('Another server')
    expect(screen.getByLabelText('Server')).toHaveValue('https://typed.example')
    fill({ server: '' })
    expect(screen.getByLabelText('Server')).toHaveValue('')
  })

  it('keeps the URL field the admin is in when the list arrives late', async () => {
    const list = deferred()
    renderDialog({ routes: { [SAVED]: list.handler } })
    const field = screen.getByLabelText('Server')
    act(() => field.focus())
    list.answer(jsonResponse(saved))
    expect(await picker()).toHaveTextContent('Another server')
    expect(screen.getByLabelText('Server')).toHaveFocus()
  })

  it('chooses no saved server for a source whose server is hidden', async () => {
    renderDialog({ prefill: { server: '', app: '', env: '' }, routes: { [SAVED]: () => jsonResponse(saved) } })
    expect(await picker()).toHaveTextContent('Another server')
  })

  it('for a change of source shows its own server, never the default', async () => {
    renderDialog({ prefill: { server: 'https://unsaved.example', app: 'a', env: 'b' }, routes: { [SAVED]: () => jsonResponse(saved) } })
    expect(await picker()).toHaveTextContent('Another server')
    expect(screen.getByLabelText('Server')).toHaveValue('https://unsaved.example')
  })

  it('for a change of source on a saved server chooses that one', async () => {
    renderDialog({ prefill: { server: 'https://work.example/cfg', app: 'a', env: 'b' }, routes: { [SAVED]: () => jsonResponse(saved) } })
    expect(await picker()).toHaveTextContent('work (https://work.example/cfg)')
  })

  it('still takes a typed server when the list cannot be loaded', async () => {
    renderDialog({ routes: { [SAVED]: () => jsonResponse({ error: 'internal error' }, 500), [ATTACH]: () => jsonResponse(attachAnswer) } })
    expect(await screen.findByText('The saved config servers could not be loaded; type the server instead.')).toBeInTheDocument()
    fill(good)
    submit()
    await vi.waitFor(() => expect(callsTo(ATTACH)).toHaveLength(1))
  })

  it('says where to save a server when none is saved', async () => {
    renderDialog()
    expect(await screen.findByText('To pick it from a list next time, save it on the Config servers page.')).toBeInTheDocument()
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
  })
})
