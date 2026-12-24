// The browser scenes of the demo video (lab/demo/record.sh). One test is one scene; run one at a time with --grep.
import { expect, test, type Page } from '@playwright/test'
import { writeFileSync } from 'node:fs'
import { configPassword, freshCode, panelPassword } from '../helpers'

const panel = 'https://server:7780'
const config = 'http://config-server-web:8080'
const size = { width: 1280, height: 640 }
const pause = (page: Page, ms = 1500) => page.waitForTimeout(ms)

test.use({ viewport: size, video: { mode: 'on', size }, ignoreHTTPSErrors: true, launchOptions: { slowMo: 250 } })

// Saves the scene's video and how many seconds of blank start to cut from it.
async function scene(page: Page, name: string, run: () => Promise<void>, prepare?: () => Promise<void>) {
  const opened = Date.now()
  await prepare?.()
  writeFileSync(`results/${name}.skip`, ((Date.now() - opened) / 1000).toFixed(2))
  await run()
  await pause(page, 2000)
  const video = page.video()!
  await page.close()
  await video.saveAs(`results/${name}.webm`)
}

// Loads the sign-in page before the cut, so a scene does not start blank.
async function openLogin(page: Page) {
  await page.goto(`${panel}/login`)
  await expect(page.getByLabel('Password')).toBeVisible()
}

async function signIn(page: Page, code: string) {
  await pause(page, 800)
  await page.getByLabel('Username').fill('admin')
  await page.getByLabel('Password').fill(panelPassword())
  await page.getByLabel('TOTP Code').fill(code)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('button', { name: 'Logout' })).toBeVisible()
}

test('machines', async ({ page }) => {
  let code = ''
  await scene(
    page,
    'machines',
    async () => {
      await signIn(page, code)
      await pause(page)
      await page.getByRole('button', { name: /laptop/i }).first().click()
      await pause(page)
      await page.getByRole('tab', { name: 'Profiles' }).click()
      await pause(page, 2500)
    },
    async () => {
      code = await freshCode()
      await openLogin(page)
    },
  )
})

test('config', async ({ page }) => {
  const open = async () => {
    await page.goto(config)
    await expect(page.getByRole('textbox', { name: 'Username' })).toBeVisible()
  }
  const run = async () => {
    await pause(page, 800)
    await page.getByRole('textbox', { name: 'Username' }).fill('admin')
    await page.getByRole('textbox', { name: 'Password' }).fill(configPassword())
    await page.getByRole('button', { name: 'Sign in' }).click()
    await pause(page)
    await page.getByRole('main').getByText('demo-app').click()
    await page.getByRole('button', { name: 'Editor' }).first().click()
    const editor = page.locator('.cm-content').first()
    await expect(editor).toContainText('MY_API_URL')
    await pause(page)
    const lines = await editor.locator('.cm-line').allTextContents()
    const value = JSON.parse(lines.join('\n'))
    value.FEATURE_SEARCH = 'on'
    await editor.click()
    await page.keyboard.press('Control+A')
    await page.keyboard.insertText(JSON.stringify(value, null, 2))
    await pause(page)
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: 'Save' })).toBeDisabled()
  }
  await scene(page, 'config', run, open)
})

test('push', async ({ page }) => {
  let code = ''
  await scene(
    page,
    'push',
    async () => {
      await signIn(page, code)
      await page.goto(`${panel}/profiles/local`)
      await pause(page)
      await page.getByRole('button', { name: 'Set variable on laptop' }).click()
      const dialog = page.getByRole('dialog')
      await dialog.getByLabel('Variable').fill('GREETING')
      await dialog.getByLabel('Value').first().fill('hello-from-the-panel')
      await pause(page)
      await dialog.getByRole('button', { name: 'Apply' }).click()
      await expect(page.getByText('GREETING set on laptop.')).toBeVisible()
      await pause(page, 2500)
    },
    async () => {
      code = await freshCode()
      await openLogin(page)
    },
  )
})
