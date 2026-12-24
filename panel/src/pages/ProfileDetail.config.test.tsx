import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { ProfileDetail } from './ProfileDetail'
import { callsTo, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'
import { attachAnswer, localConfig, onlineMachine, parentMissingConfig } from '../components/config/configFixtures'

// GET /api/v1/profiles/dev as the hub writes it in phase G: laptop's dev
// takes variables from a config server the person set there, old-box's dev
// got its source from the parent, vault-box's dev has secret references
// (locked: the hub empties its names).
const profileBody = {
  name: 'dev',
  instances: [
    { machine: 'laptop', varNames: ['TOKEN', 'LOCAL_ONLY'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false, config: localConfig },
    { machine: 'old-box', varNames: null, hostsEntryCount: 0, remoteWritten: true, hasReferences: false, locked: false, config: parentMissingConfig },
    {
      machine: 'vault-box',
      varNames: [],
      hostsEntryCount: 0,
      remoteWritten: false,
      hasReferences: true,
      locked: true,
      config: { ...localConfig, remoteNames: [], remoteCount: 3 },
    },
  ],
}

const machines = {
  machines: [
    onlineMachine,
    { ...onlineMachine, name: 'old-box', caps: ['inventory'], system: { ...onlineMachine.system!, envmgrVersion: '1.0.0-beta.12' } },
    { ...onlineMachine, name: 'vault-box' },
  ],
}

const ATTACH = 'PUT /api/v1/machines/laptop/profiles/dev/source'

function renderDetail(routes: Record<string, RouteHandler> = {}) {
  routeFetch({
    'GET /api/v1/profiles/dev': () => jsonResponse(profileBody),
    'GET /api/v1/machines': () => jsonResponse(machines),
    ...routes,
  })
  return render(
    <MemoryRouter initialEntries={['/profiles/dev']}>
      <Routes>
        <Route path="/profiles/:name" element={<ProfileDetail />} />
      </Routes>
    </MemoryRouter>,
  )
}

// card is the Card of one machine's instance.
function card(machine: string): HTMLElement {
  const heading = screen.getByRole('heading', { name: machine })
  return heading.closest('.MuiCard-root') as HTMLElement
}

describe('ProfileDetail with config-server sources', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shows the badge, the source card and the two variable tables', async () => {
    renderDetail()
    await screen.findByRole('button', { name: 'Change the config-server source on laptop' })
    const laptop = card('laptop')
    expect(within(laptop).getByRole('img', { name: 'config-server source: billing/dev on https://config.example.com/tenant-a' })).toBeInTheDocument()
    expect(within(laptop).getByText('Local overrides')).toBeInTheDocument()
    expect(within(laptop).getByText('From the config server')).toBeInTheDocument()
    const remote = within(laptop).getByRole('table', { name: 'Variables from the config server on laptop' })
    expect(within(remote).getByText('TOKEN')).toBeInTheDocument()
    expect(within(remote).getByText('stays on the machine; overridden locally')).toBeInTheDocument()
    expect(within(remote).queryByRole('button')).not.toBeInTheDocument()
    // The local rows keep Reveal and Unset; the remote rows have none.
    expect(within(laptop).getByRole('button', { name: 'Reveal TOKEN on laptop' })).toBeInTheDocument()
    expect(within(laptop).queryByRole('button', { name: 'Reveal API_URL on laptop' })).not.toBeInTheDocument()
    expectUniqueControlNames()
  })

  it('shows the parent-set source of an older machine with its update banner and no buttons', async () => {
    renderDetail()
    await screen.findByRole('button', { name: 'Change the config-server source on laptop' })
    const box = card('old-box')
    expect(within(box).getByText('set by parent')).toBeInTheDocument()
    expect(within(box).getByRole('note')).toHaveTextContent('This machine runs an older envmgr')
    expect(within(box).queryByText(/agent allow config/)).not.toBeInTheDocument()
    expect(within(box).queryByRole('button', { name: /config-server source/ })).not.toBeInTheDocument()
    expect(within(box).getByText(/^Not accepted on the machine/)).toBeInTheDocument()
    expect(within(box).getByText('No names are reported for this source until the machine holds a key for exactly this app/env.')).toBeInTheDocument()
  })

  it('shows neither variable table for a locked profile, and the locked banner', async () => {
    renderDetail()
    await screen.findByRole('button', { name: 'Change the config-server source on laptop' })
    const box = card('vault-box')
    expect(within(box).getByRole('note')).toHaveTextContent('secret references')
    expect(within(box).queryByText('From the config server')).not.toBeInTheDocument()
    expect(within(box).queryByRole('table')).not.toBeInTheDocument()
  })

  it('offers nothing when the machine list cannot be read', async () => {
    renderDetail({ 'GET /api/v1/machines': () => jsonResponse({ error: 'internal error' }, 500) })
    await screen.findByRole('heading', { name: 'laptop' })
    expect(await within(card('laptop')).findByRole('note')).toHaveTextContent("could not read this machine's state")
    expect(screen.queryByRole('button', { name: /config-server source/ })).not.toBeInTheDocument()
  })

  it('attaches a new source with a TOTP code, says what the machine reported and reads the page again', async () => {
    renderDetail({ [ATTACH]: () => jsonResponse(attachAnswer) })
    fireEvent.click(await screen.findByRole('button', { name: 'Change the config-server source on laptop' }))
    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Server'), { target: { value: 'https://config.example.com' } })
    fireEvent.change(within(dialog).getByLabelText('TOTP code'), { target: { value: '654321' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Attach' }))

    // The profile's locked banner (vault-box) is an alert too.
    const notice = (await screen.findByText(/^The config-server source of dev on laptop is now billing\/dev\./)).closest('[role="alert"]') as HTMLElement
    expect(notice).toHaveTextContent('run `envmgr config login --profile dev`')
    expect(notice).toHaveTextContent('`envmgr config accept dev`')
    expect(notice).not.toHaveTextContent('--server')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(callsTo(ATTACH)).toEqual([{ server: 'https://config.example.com', app: 'billing', env: 'dev', totpCode: '654321' }])
    await vi.waitFor(() => expect(callsTo('GET /api/v1/profiles/dev').length).toBeGreaterThanOrEqual(2))
    expect(callsTo('GET /api/v1/machines').length).toBeGreaterThanOrEqual(2)
  })

  it('offers Attach on a machine whose profile has no source', async () => {
    routeFetch({
      'GET /api/v1/profiles/dev': () =>
        jsonResponse({ name: 'dev', instances: [{ ...profileBody.instances[0], config: undefined }] }),
      'GET /api/v1/machines': () => jsonResponse(machines),
    })
    render(
      <MemoryRouter initialEntries={['/profiles/dev']}>
        <Routes>
          <Route path="/profiles/:name" element={<ProfileDetail />} />
        </Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByRole('button', { name: 'Attach a config-server source on laptop' })).toBeInTheDocument()
    expect(screen.getByText('No config-server source')).toBeInTheDocument()
    expect(screen.queryByText('Local overrides')).not.toBeInTheDocument()
    expect(screen.queryByText('From the config server')).not.toBeInTheDocument()
  })

  it('shows only the invalid text and Detach for a dropped block', async () => {
    routeFetch({
      'GET /api/v1/profiles/dev': () =>
        jsonResponse({ name: 'dev', instances: [{ ...profileBody.instances[0], config: undefined, configInvalid: true }] }),
      'GET /api/v1/machines': () => jsonResponse(machines),
    })
    render(
      <MemoryRouter initialEntries={['/profiles/dev']}>
        <Routes>
          <Route path="/profiles/:name" element={<ProfileDetail />} />
        </Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByRole('button', { name: 'Detach the config-server source on laptop' })).toBeInTheDocument()
    expect(screen.getByText('the machine sent a config-server summary the parent could not accept')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^(Attach|Change) the config-server/ })).not.toBeInTheDocument()
  })
})
