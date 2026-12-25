import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ConfigServers } from './ConfigServers'
import type { SavedServer } from '../api/configServers'
import { callsTo, deferred, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'
import type { RouteHandler } from '../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../test-utils/uniqueNames'

const LIST = 'GET /api/v1/config-servers'
const home: SavedServer = { name: 'home', url: 'https://home.example', default: true }
const work: SavedServer = { name: 'work', url: 'https://work.example', default: false }

// renderPage keeps the list like the hub, so a refresh shows what was saved.
function renderPage(first: SavedServer[], routes: Record<string, RouteHandler> = {}, state?: object) {
  const hub = { servers: first }
  routeFetch({ [LIST]: () => jsonResponse(hub), ...routes })
  render(
    <MemoryRouter initialEntries={[{ pathname: '/config-servers', state }]}>
      <ConfigServers />
    </MemoryRouter>,
  )
  return hub
}

const button = (name: string) => screen.getByRole('button', { name })
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })

describe('Config servers page', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('lists the saved servers with their URL and the default', async () => {
    renderPage([home, work])
    expect(await screen.findByRole('heading', { name: 'home' })).toBeInTheDocument()
    expect(screen.getByText('https://work.example')).toBeInTheDocument()
    expect(screen.getAllByText('default')).toHaveLength(1)
    expect(screen.queryByText('Your admin is ready')).not.toBeInTheDocument()
    expectUniqueControlNames()
  })

  it('adds the first server as the default and shows it', async () => {
    const PUT = 'PUT /api/v1/config-servers/home?create=1'
    const hub = renderPage([], {
      [PUT]: () => {
        hub.servers = [home]
        return jsonResponse({ ok: true })
      },
    })
    expect(await screen.findByText('No config servers saved yet.')).toBeInTheDocument()
    fireEvent.click(button('Add a config server'))
    expect(screen.getByRole('checkbox')).toBeChecked()
    expectUniqueControlNames()
    type('Name', ' home ')
    type('URL', ' https://home.example ')
    fireEvent.click(button('Save'))
    expect(await screen.findByRole('heading', { name: 'home' })).toBeInTheDocument()
    expect(callsTo(PUT)).toEqual([{ url: 'https://home.example', default: true }])
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByText(/^home was saved\./)).toBeInTheDocument()
  })

  it('does not offer a second server as the default by itself', async () => {
    renderPage([home])
    fireEvent.click(await screen.findByRole('button', { name: 'Add a config server' }))
    expect(screen.getByRole('checkbox')).not.toBeChecked()
  })

  it.each([
    ['', 'https://h.example', /^The name must be/],
    ['a.b', 'https://h.example', /^The name must be/],
    ['a', '', /^url is required$/],
    ['a', 'http://h.example', /^server must be an https URL/],
    ['a', 'https://h.example/', /^server must be https:\/\/<host>/],
  ])('refuses the name %j with the URL %j before any request', async (name, url, text) => {
    renderPage([])
    await screen.findByText('No config servers saved yet.')
    fireEvent.click(button('Add a config server'))
    type('Name', name)
    type('URL', url)
    fireEvent.click(button('Save'))
    expect(within(screen.getByRole('dialog')).getByRole('alert')).toHaveTextContent(text)
    expect(vi.mocked(fetch).mock.calls).toHaveLength(1)
  })

  it('keeps the dialog and what was typed when the hub refuses', async () => {
    renderPage([home], { 'PUT /api/v1/config-servers/home?create=1': () => jsonResponse({ error: 'config server already exists' }, 409) })
    fireEvent.click(await screen.findByRole('button', { name: 'Add a config server' }))
    type('Name', 'home')
    type('URL', 'https://other.example')
    fireEvent.click(button('Save'))
    expect(await screen.findByText('config server already exists')).toBeInTheDocument()
    expect(screen.getByLabelText('URL')).toHaveValue('https://other.example')
    expect(button('Save')).toBeEnabled()
  })

  it('changes a server under its own name, once', async () => {
    const answer = deferred()
    const PUT = 'PUT /api/v1/config-servers/work'
    renderPage([home, work], { [PUT]: answer.handler })
    fireEvent.click(await screen.findByRole('button', { name: 'Edit config server work' }))
    expect(screen.getByLabelText('Name')).toBeDisabled()
    type('URL', 'https://w2.example')
    fireEvent.click(screen.getByRole('checkbox'))
    fireEvent.click(button('Save'))
    expect(button('Save')).toBeDisabled()
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    answer.answer(jsonResponse({ ok: true }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(callsTo(PUT)).toEqual([{ url: 'https://w2.example', default: true }])
  })

  it('leaves the default alone when only the URL of a server changes', async () => {
    const PUT = 'PUT /api/v1/config-servers/home'
    renderPage([home, work], { [PUT]: () => jsonResponse({ ok: true }) })
    fireEvent.click(await screen.findByRole('button', { name: 'Edit config server home' }))
    type('URL', 'https://h2.example')
    fireEvent.click(button('Save'))
    await waitFor(() => expect(callsTo(PUT)).toEqual([{ url: 'https://h2.example' }]))
  })

  it('does not offer a new server as the default while the list cannot be read', async () => {
    renderPage([], { [LIST]: () => jsonResponse({ error: 'internal error' }, 500) })
    expect(await screen.findByText('internal error')).toBeInTheDocument()
    expect(screen.queryByText('No config servers saved yet.')).not.toBeInTheDocument()
    fireEvent.click(button('Add a config server'))
    expect(screen.getByRole('checkbox')).not.toBeChecked()
  })

  it('deletes after a confirmation that says what stays', async () => {
    const DELETE = 'DELETE /api/v1/config-servers/work'
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValue(true)
    const hub = renderPage([home, work], {
      [DELETE]: () => {
        hub.servers = [home]
        return jsonResponse({ ok: true })
      },
    })
    fireEvent.click(await screen.findByRole('button', { name: 'Delete config server work' }))
    expect(callsTo(DELETE)).toHaveLength(0)
    expect(confirm).toHaveBeenCalledWith('Delete the saved config server work? Profiles that already use it keep it.')
    fireEvent.click(button('Delete config server work'))
    await waitFor(() => expect(screen.queryByText('https://work.example')).not.toBeInTheDocument())
  })

  it('shows a failed delete', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    renderPage([work], { 'DELETE /api/v1/config-servers/work': () => jsonResponse({ error: 'config server not found' }, 404) })
    fireEvent.click(await screen.findByRole('button', { name: 'Delete config server work' }))
    expect(await screen.findByText('config server not found')).toBeInTheDocument()
  })

  it('is the optional last step of the setup, until a server is saved', async () => {
    renderPage([], {}, { firstRun: true })
    expect(await screen.findByText('Your admin is ready')).toBeInTheDocument()
    expect(screen.getByText(/^One optional step is left/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Skip for now' })).toHaveAttribute('href', '/machines')
  })

  it('leads on to the machines once a server is saved', async () => {
    renderPage([home], {}, { firstRun: true })
    expect(await screen.findByRole('link', { name: 'Go to machines' })).toHaveAttribute('href', '/machines')
    expect(screen.queryByText(/^One optional step is left/)).not.toBeInTheDocument()
  })
})
