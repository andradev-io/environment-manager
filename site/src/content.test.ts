import { existsSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { FEATURES, INSTALL_TABS, detectInstall } from './content'

const media = resolve(dirname(fileURLToPath(import.meta.url)), '../../docs/showcase/media')

describe('content', () => {
  it('every feature points at a committed showcase file', () => {
    for (const f of FEATURES) expect(existsSync(resolve(media, f.media)), f.media).toBe(true)
  })

  it('feature ids and install ids are unique', () => {
    expect(new Set(FEATURES.map((f) => f.id)).size).toBe(FEATURES.length)
    expect(new Set(INSTALL_TABS.map((t) => t.id)).size).toBe(INSTALL_TABS.length)
  })

  it('install commands use https only', () => {
    for (const t of INSTALL_TABS) expect(t.command).not.toMatch(/http:\/\//)
  })

  it('detects windows, defaults to unix', () => {
    expect(detectInstall('Mozilla/5.0 (Windows NT 10.0; Win64; x64)')).toBe('windows')
    expect(detectInstall('Mozilla/5.0 (X11; Linux x86_64)')).toBe('unix')
    expect(detectInstall('')).toBe('unix')
  })
})
