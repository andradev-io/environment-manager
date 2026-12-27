import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { MachineDetail } from './MachineDetail'
import { callsTo, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'
import { attachAnswer, localConfig, parentMissingConfig } from '../components/config/configFixtures'

// GET /api/v1/machines/laptop as the hub writes it in phase G: the machine
// allows config-server sources, and its inventory's profiles carry their
// config block (or configInvalid when the hub dropped it).
const machine = {
  name: 'laptop',
  role: 'rw',
  caps: ['inventory', 'config'],
  enrolledAt: '2026-12-01T10:00:00Z',
  online: true,
  inventory: {
    system: { os: 'linux', arch: 'amd64', hostname: 'laptop', envmgrVersion: '1.0.0-beta.12', shells: null },
    profiles: [
      { name: 'dev', varNames: ['TOKEN'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, config: localConfig },
      { name: 'shop', varNames: null, hostsEntryCount: 0, remoteWritten: true, hasReferences: false, config: parentMissingConfig },
      { name: 'vault', varNames: [], hostsEntryCount: 0, remoteWritten: false, hasReferences: true, config: { ...localConfig, remoteNames: [] } },
      { name: 'odd', varNames: [], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, configInvalid: true },
      { name: 'plain', varNames: ['A'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false },
    ],
    hash: 'abc',
    collectedAt: '2026-12-09T08:00:00Z',
  },
}

const NEW_ATTACH = 'PUT /api/v1/machines/laptop/profiles/billing/source'

function renderDetail(body: unknown, routes: Record<string, RouteHandler> = {}) {
  routeFetch({ 'GET /api/v1/machines/laptop': () => jsonResponse(body), ...routes })
  render(
    <MemoryRouter initialEntries={['/machines/laptop']}>
      <Routes>
        <Route path="/machines/:name" element={<MachineDetail />} />
      </Routes>
    </MemoryRouter>,
  )
}

async function openProfilesTab() {
  await screen.findByRole('heading', { name: 'laptop' })
  fireEvent.click(screen.getByRole('tab', { name: 'Profiles' }))
}

describe('MachineDetail with config-server sources', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shows each profile’s source badge; a locked profile stays locked', async () => {
    renderDetail(machine)
    await openProfilesTab()
    expect(screen.getByRole('columnheader', { name: 'Source' })).toBeInTheDocument()
    const dev = screen.getByRole('row', { name: /^dev / })
    expect(within(dev).getByText('billing/dev')).toBeInTheDocument()
    expect(within(dev).queryByText('set by parent')).not.toBeInTheDocument()
    expect(within(screen.getByRole('row', { name: /^shop / })).getByText('set by parent')).toBeInTheDocument()
    const vault = screen.getByRole('row', { name: /^vault / })
    expect(within(vault).getByText('🔒')).toBeInTheDocument()
    expect(within(vault).getByText('billing/dev')).toBeInTheDocument()
    expect(within(screen.getByRole('row', { name: /^odd / })).getByText('invalid config-server summary')).toBeInTheDocument()
    expect(within(screen.getByRole('row', { name: /^plain / })).queryByText('config-server')).not.toBeInTheDocument()
    expectUniqueControlNames()
  })

  it('attaches a source to a new profile name and reads the machine again', async () => {
    renderDetail(machine, { [NEW_ATTACH]: () => jsonResponse(attachAnswer) })
    await openProfilesTab()
    fireEvent.click(screen.getByRole('button', { name: 'Attach a config-server source' }))
    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Profile'), { target: { value: 'billing' } })
    fireEvent.change(within(dialog).getByLabelText('Server'), { target: { value: 'https://config.example.com' } })
    fireEvent.change(within(dialog).getByLabelText('App'), { target: { value: 'billing' } })
    fireEvent.change(within(dialog).getByLabelText('Env'), { target: { value: 'dev' } })
    fireEvent.change(within(dialog).getByLabelText('TOTP code'), { target: { value: '123456' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Attach' }))

    expect(await screen.findByText('The config-server source of billing on laptop is now billing/dev.')).toBeInTheDocument()
    expect(callsTo(NEW_ATTACH)).toEqual([{ server: 'https://config.example.com', app: 'billing', env: 'dev', totpCode: '123456' }])
    // The message shows before the machine is read again.
    await waitFor(() => expect(callsTo('GET /api/v1/machines/laptop').length).toBeGreaterThanOrEqual(2))
  })

  it('shows the allow command instead of the attach button without the config allowance', async () => {
    renderDetail({ ...machine, caps: ['inventory'] })
    await openProfilesTab()
    expect(screen.getByRole('note')).toHaveTextContent('On that machine, run `envmgr agent allow config`')
    expect(screen.queryByRole('button', { name: 'Attach a config-server source' })).not.toBeInTheDocument()
  })

  it('says to update an older machine, never the allow command', async () => {
    renderDetail({ ...machine, caps: ['inventory'], inventory: { ...machine.inventory, system: { ...machine.inventory.system, envmgrVersion: '1.0.0-beta.11' } } })
    await openProfilesTab()
    expect(screen.getByRole('note')).toHaveTextContent('This machine runs an older envmgr; update envmgr on this machine to attach config-server sources')
    expect(screen.queryByText(/agent allow config/)).not.toBeInTheDocument()
  })

  it('says update for a machine without an inventory and without the allowance', async () => {
    renderDetail({ ...machine, caps: [], inventory: undefined })
    await openProfilesTab()
    expect(screen.getByText(/No inventory collected yet/)).toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('This machine runs an older envmgr')
  })

  it('offers no attach on an offline or read-only machine', async () => {
    renderDetail({ ...machine, online: false })
    await openProfilesTab()
    expect(screen.getByRole('note')).toHaveTextContent('This machine is offline')
    expect(screen.queryByRole('button', { name: 'Attach a config-server source' })).not.toBeInTheDocument()
  })

  it('lists config among the removable grants', async () => {
    renderDetail(machine)
    await screen.findByRole('heading', { name: 'laptop' })
    fireEvent.click(screen.getByRole('tab', { name: 'Grants' }))
    expect(screen.getByRole('button', { name: 'Remove grant config' })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: /^Remove grant / })).toHaveLength(2)
  })
})
