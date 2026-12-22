// What the specs share: the lab's generated secrets, one-time codes and signing in.
import { expect, test as base, type Page } from '@playwright/test'
import { createHmac } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'

const read = (path: string) => readFileSync(path, 'utf8').trim()
export const panelPassword = () => read('/lab/admin/panel-password')
export const configPassword = () => read('/lab/admin/config-admin-password')
export const apiKey = () => read('/lab/share/config-api-key')
export const recoveryCodes = () => read('/lab/admin/admin-init.log').match(/\b[A-Za-z0-9]{4,}(?:-[A-Za-z0-9]{4,})+\b/g) ?? []
const totpSecret = () => JSON.parse(read('/data/parent/admin-creds.json')).totpSecret as string

function totp(step: number): string {
  let bits = ''
  for (const c of totpSecret().replace(/=+$/, '').toUpperCase()) {
    bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')
  }
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((b) => parseInt(b, 2)))
  const counter = Buffer.alloc(8)
  counter.writeBigUInt64BE(BigInt(step))
  const mac = createHmac('sha1', key).update(counter).digest()
  const at = mac[mac.length - 1] & 15
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0')
}

// The hub takes each time step once, so every call waits for a step that was not used yet. The last one is kept in
// a file: Playwright starts a new worker process after a failure.
const STEP_FILE = '/tmp/totp-step'
export async function freshCode(): Promise<string> {
  const used = existsSync(STEP_FILE) ? Number(read(STEP_FILE)) : 0
  const now = () => Math.floor(Date.now() / 30_000)
  while (now() <= used) await new Promise((r) => setTimeout(r, 500))
  const step = now()
  writeFileSync(STEP_FILE, String(step))
  return totp(step)
}

// The admin account lab-admin-init creates.
export const panelUsername = 'admin'

export async function signIn(page: Page, path = '/login') {
  await page.goto(path)
  await page.getByLabel('Username').fill(panelUsername)
  await page.getByLabel('Password').fill(panelPassword())
  await page.getByLabel('TOTP Code').fill(await freshCode())
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('button', { name: 'Logout' })).toBeVisible()
}

// Every test fails on a page error, and on a URL or console line that carries a value the tests wrote (7.12).
export const SECRET_VALUES = ['seeded-value', 'set-from-panel', 'template-secret-value']
export const test = base.extend<{ leakCheck: void }>({
  leakCheck: [
    async ({ context }, use) => {
      const seen: string[] = []
      const errors: string[] = []
      context.on('page', (page) => {
        page.on('pageerror', (e) => errors.push(e.message))
        page.on('console', (m) => seen.push(m.text()))
        page.on('request', (r) => seen.push(r.url()))
      })
      await use()
      expect(errors, 'page errors').toEqual([])
      for (const value of SECRET_VALUES) expect(seen.filter((s) => s.includes(value))).toEqual([])
    },
    { auto: true },
  ],
})
export { expect }
