import { existsSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { DEMOS, DEMO_LANGS, FEATURES, INSTALL_TABS, detectInstall } from './content'

const media = resolve(dirname(fileURLToPath(import.meta.url)), '../../docs/showcase/media')

describe('content', () => {
  it('every feature points at a committed showcase file', () => {
    for (const f of FEATURES) expect(existsSync(resolve(media, f.media)), f.media).toBe(true)
  })

  const recordings = Object.entries(DEMOS).flatMap(([id, byLang]) =>
    DEMO_LANGS.map((l) => ({ name: `${id} (${l.id})`, ...byLang[l.id] })),
  )

  it('every demo video and poster is committed', () => {
    const missing = recordings.flatMap((r) => [r.video, r.poster]).filter((f) => !existsSync(resolve(media, f)))
    expect(missing).toEqual([])
  })

  it('demo chapters start at zero and increase', () => {
    for (const r of recordings) {
      const times = r.chapters.map((c) => c.at)
      expect(times[0], r.name).toBe(0)
      expect(times, r.name).toEqual([...new Set(times)].sort((a, b) => a - b))
    }
  })

  it('both languages of a demo have the same number of chapters', () => {
    for (const d of Object.values(DEMOS)) expect(d.pt.chapters.length).toBe(d.en.chapters.length)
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
