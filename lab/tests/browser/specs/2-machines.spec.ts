import { expect, freshCode, signIn, test } from '../helpers'

test('7.3 machines, inventory and hosts', async ({ page }) => {
  await signIn(page)
  await expect(page.getByRole('heading', { name: 'MACHINES' })).toBeVisible()
  await page.getByRole('button', { name: /^laptop/ }).click()
  await expect(page.getByText('Online', { exact: true })).toBeVisible()
  await expect(page.getByText('envmgr Version')).toBeVisible()
  await page.getByRole('tab', { name: 'Profiles' }).click()
  await expect(page.getByRole('link', { name: 'e2e-web' })).toBeVisible()
  await page.getByRole('tab', { name: 'Hosts' }).click()
  await expect(page.getByRole('cell', { name: 'web.lab.test' })).toBeVisible()
})

test('7.4 reveal needs a fresh code; values are masked before', async ({ page }) => {
  await signIn(page)
  await page.goto('/profiles/e2e-web')
  await expect(page.getByText('= ••••••••')).toBeVisible()
  await expect(page.getByText('seeded-value')).toHaveCount(0)
  await page.getByRole('button', { name: 'Reveal GREETING on laptop' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('TOTP Code').fill('000000')
  await dialog.getByRole('button', { name: 'Reveal' }).click()
  await expect(dialog.getByText(/invalid TOTP code/i)).toBeVisible()
  await dialog.getByLabel('TOTP Code').fill(await freshCode())
  await dialog.getByRole('button', { name: 'Reveal' }).click()
  await expect(dialog.getByText('seeded-value')).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
})
