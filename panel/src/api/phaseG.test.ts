import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from './http'
import {
  MIN_CONFIG_VERSION,
  attachSource,
  configFailureOf,
  configVersionSupport,
  detachSource,
} from './phaseG'
import { callsTo, jsonResponse, routeFetch } from '../test-utils/fetchRoutes'

const ATTACH = 'PUT /api/v1/machines/lap%20top/profiles/dev.1/source'
const DETACH = 'DELETE /api/v1/machines/lap%20top/profiles/dev.1/source'

// The attach answer exactly as section 4.10 writes it.
const attachAnswer = {
  changed: true,
  keyState: 'missing',
  needsAccept: true,
  source: { type: 'config-server', server: 'https://config.example.com', app: 'billing', env: 'dev', setBy: 'parent' },
}

describe('phaseG calls', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('attaches with PUT on the source path and exactly the four body keys', async () => {
    routeFetch({ [ATTACH]: () => jsonResponse(attachAnswer) })
    const extra = { server: 'https://config.example.com', app: 'billing', env: 'dev', totpCode: '123456', apiKey: 'nope' }
    const answer = await attachSource('lap top', 'dev.1', extra)
    expect(answer).toEqual(attachAnswer)
    expect(callsTo(ATTACH)).toEqual([{ server: 'https://config.example.com', app: 'billing', env: 'dev', totpCode: '123456' }])
  })

  it('refuses a code that is not 6 digits before any request', async () => {
    routeFetch({})
    for (const totpCode of ['', '12345', '1234567', 'abcdef', ' 12345']) {
      await expect(attachSource('m', 'p', { server: 'https://a.test', app: 'a', env: 'e', totpCode })).rejects.toThrow(
        'a 6-digit TOTP code is required',
      )
    }
    expect(fetch).not.toHaveBeenCalled()
  })

  it('detaches with DELETE and no body', async () => {
    routeFetch({ [DETACH]: () => jsonResponse({ changed: false }) })
    expect(await detachSource('lap top', 'dev.1')).toEqual({ changed: false })
    const init = vi.mocked(fetch).mock.calls[0][1]
    expect(init?.body).toBeUndefined()
  })

  it('carries the hub code and status of a refusal', async () => {
    routeFetch({ [DETACH]: () => jsonResponse({ error: 'agent is offline', code: 'offline' }, 409) })
    const err = await detachSource('lap top', 'dev.1').catch((e: unknown) => e)
    expect(configFailureOf(err)).toEqual({ status: 409, code: 'offline', message: 'agent is offline' })
  })
})

describe('configFailureOf', () => {
  it('reads an ApiError and anything else', () => {
    expect(configFailureOf(new ApiError(502, 'x'))).toEqual({ status: 502, code: null, message: 'x' })
    expect(configFailureOf(new Error('network down'))).toEqual({ status: 0, code: null, message: 'network down' })
    expect(configFailureOf('odd')).toEqual({ status: 0, code: null, message: 'odd' })
  })
})

describe('configVersionSupport', () => {
  it('is the release phases E and F ship in', () => {
    expect(MIN_CONFIG_VERSION).toBe('1.0.0-beta.12')
  })

  it.each([
    ['1.0.0-beta.12', 'supported'],
    ['v1.0.0-beta.12', 'supported'],
    ['1.0.0-beta.100', 'supported'], // numeric: 100 > 12
    ['1.0.0', 'supported'],
    ['dev', 'supported'],
    ['', 'supported'],
    ['1.0.0-beta.11', 'too_old'],
    ['1.0.0-beta.10', 'too_old'],
    ['0.9.0', 'too_old'],
    ['banana', 'unknown'],
    ['1'.repeat(100), 'unknown'],
  ])('%s is %s', (version, want) => {
    expect(configVersionSupport(version)).toBe(want)
  })

  it('is unknown without a version', () => {
    expect(configVersionSupport(undefined)).toBe('unknown')
    expect(configVersionSupport(null)).toBe('unknown')
  })
})
