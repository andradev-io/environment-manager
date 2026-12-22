import { describe, expect, it } from 'vitest'
import { attachInputError, isConfigSegment, isProfileName, normalizeServer, validAttachServer } from './attachRules'
import { contentConfig } from '../../contentConfig'

const body = contentConfig.body

// Section 9, group 4: the ValidAttachServer table. The panel's grammar gives
// the same verdict on every row.
const REFUSED = [
  "https://a.test$(touch$IFS'x')",
  'https://a.test;id',
  'https://a.test&calc',
  'https://a.test|x',
  'https://a.test/x$(id)',
  'https://a.test/`id`',
  "https://a.test/'x'",
  'https://a.test/"x"',
  'https://a.test/a\\b',
  'https://a.test/<x>',
  'https://a.test/(x)',
  'https://a.test/%0a',
  'https://a.test/%41',
  'https://a.test/~x',
  'https://a.test/a+b',
  'https://a.test/a=b',
  'https://a.test/a,b',
  'https://user@a.test',
  'https://a.test?x=1',
  'https://a.test#frag',
  'https://A.test',
  'HTTPS://a.test',
  'Https://a.test',
  'http://LOCALHOST',
  'http://localhost:8080',
  'http://cfg.localhost',
  'http://10.0.0.5',
  'https://123',
  `https://${'a'.repeat(64)}.test`,
  `https://${'a.'.repeat(126)}ab`,
  'https://-a.test',
  'https://a-.test',
  'http://127.01.0.1',
  'http://127.1',
  'http://[::ffff:127.0.0.1]',
  'http://[0:0:0:0:0:0:0:1]',
  'https://a.test:0',
  'https://a.test:65536',
  'https://a.test:080',
  'https://a.test/a//b',
  'https://a.test/.',
  'https://a.test/..',
  'https://a.test/',
  'https://a test',
  'https://a.test/\u0001',
  'https://bücher.test',
  `https://a.test/${'x'.repeat(242)}`,
  '',
  'ftp://a.test',
  'https://',
  'http://[::1',
  'http://[::1]x',
]

const ACCEPTED = [
  'https://config.example.com',
  'https://xn--bcher-kva.example:8443/tenant-a/v1',
  'https://10.0.0.5',
  'https://[::1]',
  'http://127.0.0.1:8080',
  'http://127.0.0.2:9000',
  'http://[::1]:9000',
  'https://a.test/Tenant_A/v1.2',
  `https://${'a'.repeat(63)}.test`,
]

describe('validAttachServer', () => {
  it.each(REFUSED)('refuses %j', (s) => {
    expect(validAttachServer(s)).toBe(false)
  })

  it.each(ACCEPTED)('accepts %j', (s) => {
    expect(validAttachServer(s)).toBe(true)
  })

  it('counts 256 bytes and no more', () => {
    const base = 'https://a.test/'
    expect(validAttachServer(base + 'x'.repeat(256 - base.length))).toBe(true)
    expect(validAttachServer(base + 'x'.repeat(257 - base.length))).toBe(false)
  })

  it('accepts only bytes no shell interprets', () => {
    for (const s of ACCEPTED) {
      expect(s).toMatch(/^[a-zA-Z0-9.:/_[\]-]+$/)
    }
  })
})

describe('normalizeServer', () => {
  it('lower-cases the scheme and drops a trailing slash, like the hub', () => {
    expect(normalizeServer('HTTPS://config.example.com/')).toBe('https://config.example.com')
    expect(normalizeServer('https://config.example.com/v1//')).toBe('https://config.example.com/v1')
    expect(normalizeServer('http://localhost:8080')).toBe('http://localhost:8080')
  })

  it.each(['https://a.test?x', 'https://a.test#x', 'https://u@a.test', 'http://10.0.0.5', 'ftp://a.test', 'a.test', 'https://a|b', 'https://a.test:x1'])(
    'refuses %j',
    (s) => {
      expect(normalizeServer(s)).toBeNull()
    },
  )
})

describe('attachInputError', () => {
  const ok = { server: 'https://config.example.com', app: 'billing-service', env: 'dev' }

  it('passes a good source, spaces around the server included (the dialog sends it trimmed)', () => {
    expect(attachInputError(ok)).toBeNull()
    expect(attachInputError({ ...ok, server: '  https://config.example.com  ' })).toBeNull()
    expect(attachInputError({ ...ok, server: 'http://127.0.0.1:8080' })).toBeNull()
  })

  it('answers in the hub order with the hub texts', () => {
    // (a) required, before anything else
    expect(attachInputError({ ...ok, server: '   ' })).toBe(body.required)
    expect(attachInputError({ ...ok, app: '' })).toBe(body.required)
    expect(attachInputError({ server: 'x'.repeat(300), app: '', env: 'e' })).toBe(body.required)
    // (b) length before (c) ASCII
    expect(attachInputError({ ...ok, server: `https://a.test/${'é'.repeat(130)}` })).toBe(body.tooLong)
    // (c) ASCII before (d), whatever the parser makes of it
    expect(attachInputError({ ...ok, server: 'https://bücher.example' })).toBe(body.notAscii)
    expect(attachInputError({ ...ok, server: 'https://a test' })).toBe(body.notAscii)
    // (d) the hub's parser
    expect(attachInputError({ ...ok, server: 'https://user@a.test' })).toBe(body.notHttps)
    expect(attachInputError({ ...ok, server: 'http://10.0.0.5' })).toBe(body.notHttps)
    expect(attachInputError({ ...ok, server: 'https://a.test?x=1' })).toBe(body.notHttps)
    // (e) the attach grammar, on the string as sent (the hub does not
    // normalize it first)
    expect(attachInputError({ ...ok, server: 'https://A.test' })).toBe(body.grammar)
    expect(attachInputError({ ...ok, server: 'http://localhost:8080' })).toBe(body.grammar)
    expect(attachInputError({ ...ok, server: 'https://a.test;id' })).toBe(body.grammar)
    expect(attachInputError({ ...ok, server: 'https://a.test/%41' })).toBe(body.grammar)
    // (f) app and env last
    expect(attachInputError({ ...ok, app: '.hidden' })).toBe(body.segment)
    expect(attachInputError({ ...ok, env: 'a/b' })).toBe(body.segment)
    expect(attachInputError({ ...ok, env: 'x'.repeat(129) })).toBe(body.segment)
    expect(attachInputError({ ...ok, server: 'https://A.test', app: '.x' })).toBe(body.grammar)
  })

  it('refuses every group 4 row', () => {
    for (const server of REFUSED) {
      expect(attachInputError({ ...ok, server }), server).not.toBeNull()
    }
  })

  // Gate review finding 1: the hub checks the server as sent, and only a
  // string already in normalized form meets ValidAttachServer.
  it.each(['https://cfg.example.com/', 'HTTPS://cfg.example.com', 'https://cfg.example.com/a/', ' Https://cfg.example.com/ '])(
    'refuses %j with the grammar text, as the hub does',
    (server) => {
      expect(attachInputError({ ...ok, server })).toBe(body.grammar)
    },
  )
})

describe('names', () => {
  it('follows the profile and segment rules', () => {
    expect(isProfileName('dev')).toBe(true)
    expect(isProfileName('a'.repeat(64))).toBe(true)
    expect(isProfileName('a'.repeat(65))).toBe(false)
    expect(isProfileName('-x')).toBe(false)
    expect(isProfileName('a b')).toBe(false)
    expect(isProfileName('dev\n')).toBe(false)
    expect(isConfigSegment('billing-service')).toBe(true)
    expect(isConfigSegment('x'.repeat(128))).toBe(true)
    expect(isConfigSegment('x'.repeat(129))).toBe(false)
    expect(isConfigSegment('.x')).toBe(false)
    expect(isConfigSegment('a/b')).toBe(false)
  })
})
