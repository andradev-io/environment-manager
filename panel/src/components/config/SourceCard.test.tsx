import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { SourceCard } from './SourceCard'
import { SourceBadge } from './SourceBadge'
import { RemoteNamesTable } from './RemoteNamesTable'
import { localConfig, onlineMachine, parentMissingConfig, parentStoredConfig } from './configFixtures'
import { callsTo, jsonResponse, routeFetch } from '../../test-utils/fetchRoutes'
import { expectUniqueControlNames } from '../../test-utils/uniqueNames'
import type { InventoryConfig, Machine } from '../../api/types'

const DETACH = 'DELETE /api/v1/machines/laptop/profiles/dev/source'

function renderCard(props: {
  config?: InventoryConfig
  configInvalid?: boolean
  locked?: boolean
  machineState?: Machine | null
  onChanged?: (notice: string[]) => void
}) {
  const machineState = 'machineState' in props ? props.machineState : onlineMachine
  return render(
    <SourceCard
      profile="dev"
      machine="laptop"
      config={props.config}
      configInvalid={props.configInvalid}
      locked={props.locked ?? false}
      machineState={machineState}
      onChanged={props.onChanged ?? (() => {})}
    />,
  )
}

describe('SourceCard', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shows a person-set source: rows, the server-wide key, the last fetch', () => {
    renderCard({ config: localConfig })
    expect(screen.getByText('https://config.example.com/tenant-a')).toBeInTheDocument()
    expect(screen.getByText('billing / dev')).toBeInTheDocument()
    expect(screen.getByText('this machine')).toBeInTheDocument()
    expect(screen.getByText('API key stored on the machine (server-wide key)')).toBeInTheDocument()
    expect(screen.getByText(/\(as reported by the machine\)$/)).toBeInTheDocument()
    expect(screen.queryByText('Acceptance')).not.toBeInTheDocument()
    expect(screen.queryByText('Last error')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Change the config-server source on laptop' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Detach the config-server source on laptop' })).toBeInTheDocument()
    expectUniqueControlNames()
  })

  it('shows a parent-set source without a key: acceptance step, and nothing reported', () => {
    renderCard({ config: parentMissingConfig })
    expect(screen.getByText('the parent')).toBeInTheDocument()
    expect(
      screen.getByText(
        'Not accepted on the machine: it fetches nothing until someone there reviews the profile and runs `envmgr config accept dev`; every change from the parent asks again',
      ),
    ).toBeInTheDocument()
    expect(screen.getByText(/^no key this source may use: .*run `envmgr config login --profile dev`$/)).toBeInTheDocument()
    expect(screen.getAllByText('not reported until the machine holds a key for exactly this app/env')).toHaveLength(3)
  })

  it('shows an accepted parent-set source with its last error', () => {
    renderCard({ config: parentStoredConfig })
    expect(screen.getByText('Accepted on the machine')).toBeInTheDocument()
    expect(screen.getByText('API key stored on the machine')).toBeInTheDocument()
    expect(screen.getByText(/^the config server refused the API key \(/)).toBeInTheDocument()
  })

  it('says never and none without a fetch or a cache', () => {
    renderCard({ config: { ...localConfig, keyState: 'unknown', keyScope: undefined, lastOkAt: undefined, cachedAt: undefined, noCache: true } })
    expect(screen.getByText('never')).toBeInTheDocument()
    expect(screen.getByText('none')).toBeInTheDocument()
    expect(screen.getByText('not checked on the machine yet: run `envmgr config status dev` there')).toBeInTheDocument()
  })

  it('says where to read a hidden server, and offers no prefill of it', () => {
    renderCard({ config: { ...localConfig, server: '', serverHidden: true } })
    expect(
      screen.getByText("the machine's server URL is too long or not plain ASCII to show here; see `envmgr profile show dev` there"),
    ).toBeInTheDocument()
  })

  it('shows only the invalid text and the Detach button for a dropped block', () => {
    renderCard({ configInvalid: true })
    expect(screen.getByText('the machine sent a config-server summary the parent could not accept')).toBeInTheDocument()
    expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(['Detach'])
    expect(screen.queryByText('Server')).not.toBeInTheDocument()
  })

  it('offers Attach for a profile without a source', () => {
    renderCard({})
    expect(screen.getByText('No config-server source')).toBeInTheDocument()
    expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(['Attach'])
  })

  it.each([
    ['offline', { ...onlineMachine, online: false }, 'This machine is offline'],
    ['update', { ...onlineMachine, caps: [], system: { ...onlineMachine.system!, envmgrVersion: '1.0.0-beta.11' } }, 'This machine runs an older envmgr'],
    ['not allowed', { ...onlineMachine, caps: ['inventory'] }, 'On that machine, run `envmgr agent allow config`'],
    ['read-only', { ...onlineMachine, role: 'ro' }, 'This machine is read-only'],
    ['unknown', null, "The parent could not read this machine's state"],
  ])('shows the %s banner and no button', (_, machineState, text) => {
    renderCard({ config: localConfig, machineState })
    expect(screen.getByRole('note')).toHaveTextContent(text)
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('never names the allow command for a machine below the minimum', () => {
    renderCard({ config: localConfig, machineState: { ...onlineMachine, caps: [], system: { ...onlineMachine.system!, envmgrVersion: '1.0.0-beta.10' } } })
    expect(screen.queryByText(/agent allow config/)).not.toBeInTheDocument()
  })

  it('shows the locked banner for a profile with references', () => {
    renderCard({ config: localConfig, locked: true })
    expect(screen.getByRole('note')).toHaveTextContent('secret references')
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('offers nothing while the machine list loads', () => {
    renderCard({ config: localConfig, machineState: undefined })
    expect(screen.queryByRole('note')).not.toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('detaches after the confirmation and reports what it did', async () => {
    routeFetch({ [DETACH]: () => jsonResponse({ changed: true }) })
    const onChanged = vi.fn()
    renderCard({ config: localConfig, onChanged })
    fireEvent.click(screen.getByRole('button', { name: 'Detach the config-server source on laptop' }))
    const dialog = screen.getByRole('dialog')
    expect(dialog).toHaveTextContent('Remove the config-server source of dev on laptop? Its local overrides stay.')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Detach' }))
    await vi.waitFor(() => expect(onChanged).toHaveBeenCalled())
    expect(onChanged.mock.calls[0][0][0]).toBe('The config-server source of dev on laptop was removed; its local overrides stay.')
    expect(callsTo(DETACH)).toEqual([undefined])
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('keeps the detach dialog on a refusal with its fixed text, and the card keeps the banner', async () => {
    routeFetch({ [DETACH]: () => jsonResponse({ error: 'child said something', code: 'read_only' }, 403) })
    renderCard({ config: localConfig })
    fireEvent.click(screen.getByRole('button', { name: 'Detach the config-server source on laptop' }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Detach' }))
    expect(await screen.findByText('agent was enrolled read-only; mutations are refused')).toBeInTheDocument()
    expect(screen.queryByText('child said something')).not.toBeInTheDocument()
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    expect(screen.getByRole('note')).toHaveTextContent('This machine is read-only')
  })

  // Gate review finding 2: a lasting refusal belongs to the machine state it
  // came from; once the hub lists that machine differently, it no longer
  // holds the banner up.
  describe('a lasting refusal', () => {
    function refuseDetach(code: string, props: { locked?: boolean } = {}) {
      routeFetch({ [DETACH]: () => jsonResponse({ error: 'x', code }, code === 'secret_profile' ? 409 : 403) })
      const view = renderCard({ config: localConfig, ...props })
      fireEvent.click(screen.getByRole('button', { name: 'Detach the config-server source on laptop' }))
      fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Detach' }))
      return view
    }

    function rerenderCard(view: ReturnType<typeof renderCard>, machineState: Machine, locked = false) {
      view.rerender(
        <SourceCard profile="dev" machine="laptop" config={localConfig} locked={locked} machineState={machineState} onChanged={() => {}} />,
      )
    }

    const detachButton = { name: 'Detach the config-server source on laptop' }

    async function closeDialog() {
      const dialog = await screen.findByRole('dialog')
      await vi.waitFor(() => expect(within(dialog).getByRole('alert')).toBeInTheDocument())
      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    }

    it('stays while the hub lists the machine the same way', async () => {
      const view = refuseDetach('not_granted')
      await closeDialog()
      rerenderCard(view, { ...onlineMachine, lastSeen: 'later' })
      expect(screen.getByRole('note')).toHaveTextContent('not allowed')
      expect(screen.queryByRole('button', detachButton)).not.toBeInTheDocument()
    })

    it.each<[string, string, Machine]>([
      ['not_granted', 'the allowance listed again', { ...onlineMachine, caps: ['config', 'inventory', 'hosts'] }],
      ['not_granted', 'a new envmgr', { ...onlineMachine, system: { ...onlineMachine.system!, envmgrVersion: '1.0.0-beta.15' } }],
      ['unknown_operation', 'a new envmgr', { ...onlineMachine, system: { ...onlineMachine.system!, envmgrVersion: '1.0.0-beta.15' } }],
      ['read_only', 'its grants listed anew', { ...onlineMachine, caps: ['config'] }],
    ])('goes away after %s once the machine shows %s', async (code, _, refreshed) => {
      const view = refuseDetach(code)
      await closeDialog()
      expect(screen.getByRole('note')).toBeInTheDocument()
      rerenderCard(view, refreshed)
      expect(screen.queryByRole('note')).not.toBeInTheDocument()
      expect(screen.getByRole('button', detachButton)).toBeInTheDocument()
    })

    it('goes away after secret_profile once the profile reference flag changes', async () => {
      const view = refuseDetach('secret_profile')
      await closeDialog()
      expect(screen.getByRole('note')).toHaveTextContent(/references/i)
      rerenderCard(view, onlineMachine, true)
      rerenderCard(view, onlineMachine, false)
      expect(screen.queryByRole('note')).not.toBeInTheDocument()
      expect(screen.getByRole('button', detachButton)).toBeInTheDocument()
    })
  })

  it('cancels a detach without a request', () => {
    routeFetch({})
    renderCard({ config: localConfig })
    fireEvent.click(screen.getByRole('button', { name: 'Detach the config-server source on laptop' }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    expect(fetch).not.toHaveBeenCalled()
  })

  it('prefills Change source with the current source', () => {
    renderCard({ config: localConfig })
    fireEvent.click(screen.getByRole('button', { name: 'Change the config-server source on laptop' }))
    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByLabelText('Server')).toHaveValue('https://config.example.com/tenant-a')
    expect(within(dialog).getByLabelText('App')).toHaveValue('billing')
    expect(within(dialog).getByLabelText('Env')).toHaveValue('dev')
  })
})

describe('SourceBadge', () => {
  it('names the source in its label and marks a parent-set one', () => {
    render(<SourceBadge config={parentMissingConfig} />)
    expect(screen.getByRole('img', { name: 'config-server source: shop/prod on https://cfg.example.org' })).toBeInTheDocument()
    expect(screen.getByText('config-server')).toBeInTheDocument()
    expect(screen.getByText('shop/prod')).toBeInTheDocument()
    expect(screen.getByText('set by parent')).toBeInTheDocument()
  })

  it('has no parent chip for a local source, and says when the server is hidden', () => {
    render(<SourceBadge config={{ ...localConfig, server: '', serverHidden: true }} />)
    expect(screen.queryByText('set by parent')).not.toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'config-server source: billing/dev (server not shown)' })).toBeInTheDocument()
  })

  it('shows only that the summary was invalid, and nothing without a source', () => {
    const { container, rerender } = render(<SourceBadge configInvalid />)
    expect(screen.getByText('invalid config-server summary')).toBeInTheDocument()
    rerender(<SourceBadge />)
    expect(container).toBeEmptyDOMElement()
  })
})

describe('RemoteNamesTable', () => {
  it('lists names without values, marks local overrides and counts them', () => {
    render(<RemoteNamesTable profile="dev" machine="laptop" config={localConfig} varNames={['TOKEN', 'LOCAL_ONLY']} />)
    const table = screen.getByRole('table', { name: 'Variables from the config server on laptop' })
    expect(within(table).getAllByText('stays on the machine')).toHaveLength(2)
    expect(within(table).getByText('stays on the machine; overridden locally')).toBeInTheDocument()
    expect(within(table).queryByText('LOCAL_ONLY')).not.toBeInTheDocument()
    expect(within(table).queryByRole('button')).not.toBeInTheDocument()
    expect(screen.getByText('3 names')).toBeInTheDocument()
  })

  it('says when the list was cut', () => {
    render(<RemoteNamesTable profile="dev" machine="laptop" config={parentStoredConfig} varNames={[]} />)
    expect(screen.getByText('700 names (only the first 500 are listed)')).toBeInTheDocument()
  })

  it('explains an empty cache, and the parent-set source without a key', () => {
    const { rerender } = render(<RemoteNamesTable profile="dev" machine="laptop" config={{ ...localConfig, noCache: true, remoteNames: null, remoteCount: 0 }} varNames={[]} />)
    expect(
      screen.getByText(
        'No names from the config server yet: the machine has not fetched this source. It fetches when the profile is activated there, or with `envmgr config status dev`.',
      ),
    ).toBeInTheDocument()
    rerender(<RemoteNamesTable profile="dev" machine="laptop" config={parentMissingConfig} varNames={[]} />)
    expect(screen.getByText('No names are reported for this source until the machine holds a key for exactly this app/env.')).toBeInTheDocument()
  })

  it('copes with a null list', () => {
    render(<RemoteNamesTable profile="dev" machine="laptop" config={{ ...localConfig, remoteNames: null, remoteCount: 0 }} varNames={[]} />)
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.getByText('0 names')).toBeInTheDocument()
  })
})
