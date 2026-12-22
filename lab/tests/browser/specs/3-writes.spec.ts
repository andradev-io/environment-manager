import { expect, freshCode, signIn, test } from '../helpers'

test('7.5 set a variable and delete a profile', async ({ page }) => {
  await signIn(page)
  await page.goto('/profiles/e2e-web')
  await page.getByRole('button', { name: 'Set variable on laptop' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Variable').fill('GREETING')
  await dialog.getByLabel('Value').first().fill('set-from-panel')
  await dialog.getByRole('button', { name: 'Apply' }).click()
  await expect(page.getByText('GREETING set on laptop.')).toBeVisible()
  await expect(page.getByText('set-from-panel')).toHaveCount(0)

  await page.goto('/profiles/e2e-del')
  await page.getByRole('button', { name: 'Delete profile on laptop' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete profile' }).click()
  await expect(page.getByText('Profile e2e-del deleted on laptop.')).toBeVisible()
})

test('7.6 hosts: add, remove, apply and unapply', async ({ page }) => {
  await signIn(page)
  await page.goto('/machines/laptop')
  await page.getByRole('tab', { name: 'Hosts' }).click()
  await page.getByLabel('IP address').fill('10.0.0.21')
  await page.getByLabel('Hostnames (space separated)').fill('added.lab.test')
  await page.getByRole('button', { name: 'Add entry' }).click()
  await expect(page.getByRole('cell', { name: 'added.lab.test' })).toBeVisible()
  await page.getByLabel('Hostname', { exact: true }).fill('added.lab.test')
  await page.getByRole('button', { name: 'Remove entry' }).click()
  await expect(page.getByRole('cell', { name: 'added.lab.test' })).toHaveCount(0)

  const group = page.getByRole('heading', { name: 'profile:e2e-web' })
  await page.getByLabel('Profile').fill('e2e-web')
  await page.getByLabel('TOTP Code').fill(await freshCode())
  await page.getByRole('button', { name: 'Apply profile hosts' }).click()
  await expect(group).toBeVisible()
  await page.getByLabel('TOTP Code').fill(await freshCode())
  await page.getByRole('button', { name: 'Unapply', exact: true }).click()
  await expect(group).toHaveCount(0)
})

test('7.6b the Hosts tab names the applied profile', async ({ page }) => {
  await signIn(page)
  await page.goto('/machines/laptop')
  await page.getByRole('tab', { name: 'Hosts' }).click()
  await page.getByLabel('Profile').fill('e2e-web')
  await page.getByLabel('TOTP Code').fill(await freshCode())
  await page.getByRole('button', { name: 'Apply profile hosts' }).click()
  await expect(page.getByRole('heading', { name: 'profile:e2e-web' })).toBeVisible()
  try {
    await expect(page.getByText('Applied: e2e-web')).toBeVisible({ timeout: 5000 })
  } finally {
    await page.getByLabel('TOTP Code').fill(await freshCode())
    await page.getByRole('button', { name: 'Unapply', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'profile:e2e-web' })).toHaveCount(0)
  }
})

test('7.7 and 7.8 tag a machine, push a template, values stay hidden', async ({ page }) => {
  await signIn(page)
  await page.getByRole('button', { name: 'Tags for laptop' }).click()
  let dialog = page.getByRole('dialog')
  await dialog.getByLabel('New tag').fill('e2e')
  await dialog.getByRole('button', { name: 'Add' }).click()
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog.getByText('Tags saved.')).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel' }).click()

  await page.goto('/templates')
  await page.getByRole('button', { name: 'New template' }).click()
  dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('e2e-tpl')
  await dialog.getByRole('textbox', { name: /^Variable/ }).fill('FROM_TEMPLATE')
  await dialog.getByRole('textbox', { name: /^Value/ }).fill('template-secret-value')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved. Values are stored')).toBeVisible()

  await page.getByRole('button', { name: 'Push to tags from template e2e-tpl' }).click()
  dialog = page.getByRole('dialog')
  await dialog.getByLabel('Tags (comma separated)').fill('e2e')
  await dialog.getByRole('button', { name: 'Push', exact: true }).click()
  await expect(dialog.getByText('laptop: ok')).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel' }).click()

  await page.getByRole('button', { name: 'Edit template e2e-tpl' }).click()
  await expect(page.getByRole('dialog').getByRole('textbox', { name: /^Value/ })).toHaveValue('')
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()
  page.once('dialog', (confirm) => void confirm.accept()) // the panel asks with window.confirm here
  await page.getByRole('button', { name: 'Delete template e2e-tpl' }).click()
  await expect(page.getByRole('button', { name: 'Edit template e2e-tpl' })).toHaveCount(0)
})
