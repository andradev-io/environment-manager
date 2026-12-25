// Run only with DESTRUCTIVE=1: removes a grant the panel cannot add back, then locks this address out.
import { expect, freshCode, signIn, test } from '../helpers'

test.skip(process.env.DESTRUCTIVE !== '1', 'destructive stage only')

test('7.9 removing the hosts grant needs a code and turns hosts editing off', async ({ page }) => {
  await signIn(page)
  await page.goto('/machines/laptop')
  await page.getByRole('tab', { name: 'Grants' }).click()
  await page.getByRole('button', { name: 'Remove grant hosts' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('TOTP Code').fill(await freshCode())
  await dialog.getByRole('button', { name: 'Remove grant' }).click()
  await expect(page.getByRole('button', { name: 'Remove grant hosts' })).toHaveCount(0)
  await page.getByRole('tab', { name: 'Hosts' }).click()
  await expect(page.getByText('Hosts editing is not granted for this machine.')).toBeVisible()
})

// Wrong passwords until the hub answers 429; returns once it has.
async function lockOut(page: import('@playwright/test').Page) {
  await page.goto('/login')
  for (let i = 0; i < 12; i++) {
    await page.getByLabel('Username').fill('admin')
    await page.getByLabel('Password').fill('not-the-password')
    await page.getByLabel('TOTP Code').fill('000000')
    const answer = page.waitForResponse('**/api/v1/login')
    await page.getByRole('button', { name: 'Sign in' }).click()
    if ((await answer).status() === 429) return
  }
  throw new Error('no 429 after 12 wrong passwords')
}

test('8.4 wrong passwords lock the address out', async ({ page }) => {
  await lockOut(page)
})

test('8.4b the panel says the login is locked', async ({ page }) => {
  await lockOut(page)
  await expect(page.getByText('Too many attempts.')).toBeVisible({ timeout: 5000 })
})
