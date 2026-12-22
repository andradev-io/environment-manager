import { expect, freshCode, signIn, test } from '../helpers'

test('7.13p create a token in the panel, use it, revoke it', async ({ page, playwright, baseURL }) => {
  await signIn(page)
  await page.goto('/tokens')
  await page.getByRole('button', { name: 'New token' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('e2e-ui')
  await dialog.getByLabel('Expires').click()
  await page.getByRole('option', { name: '30 days' }).click()
  await dialog.getByLabel('TOTP Code').fill(await freshCode())
  await dialog.getByRole('button', { name: 'Create' }).click()
  const token = (await dialog.getByText(/^envmgr_[0-9a-f]{64}$/).textContent())!
  await dialog.getByRole('button', { name: 'Done, I have copied it' }).click()
  await expect(page.getByText(token)).toHaveCount(0)

  const api = await playwright.request.newContext({
    baseURL, ignoreHTTPSErrors: true, extraHTTPHeaders: { Authorization: `Bearer ${token}` },
  })
  expect((await api.get('/api/v1/machines')).status()).toBe(200)
  await page.getByRole('button', { name: 'Revoke token e2e-ui' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Revoke' }).click()
  await expect(page.getByRole('button', { name: 'Revoke token e2e-ui' })).toHaveCount(0)
  expect((await api.get('/api/v1/machines')).status()).toBe(401)
  await api.dispose()
})

test('7.18p create and delete a webhook subscription', async ({ page }) => {
  await signIn(page)
  await page.goto('/webhooks')
  await page.getByRole('button', { name: 'New subscription' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('e2e-ui')
  await dialog.getByLabel('URL').fill('http://127.0.0.1:9999/hook')
  await dialog.getByRole('button', { name: 'Create' }).click()
  await expect(dialog.getByText(/^[0-9a-f]{64}$/)).toBeVisible()
  await dialog.getByRole('button', { name: 'Done, I have copied it' }).click()
  await page.getByRole('button', { name: 'Delete subscription e2e-ui' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('button', { name: 'Delete subscription e2e-ui' })).toHaveCount(0)
})

test('7.10 the audit log names operations, never values', async ({ page }) => {
  await signIn(page)
  await page.goto('/audit')
  await expect(page.getByRole('heading', { name: 'AUDIT LOG' })).toBeVisible()
  await expect(page.getByRole('cell', { name: /reveal/i }).first()).toBeVisible()
  await expect(page.getByRole('cell', { name: 'e2e-web' }).first()).toBeVisible()
  for (const value of ['seeded-value', 'set-from-panel', 'template-secret-value']) {
    await expect(page.getByText(value)).toHaveCount(0)
  }
})
