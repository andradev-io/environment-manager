import { expect, freshCode, panelPassword, panelUsername, recoveryCodes, signIn, test } from '../helpers'

test('7.1 sign in survives a reload and a new tab', async ({ page, context }) => {
  await signIn(page)
  await page.reload()
  await expect(page.getByRole('button', { name: 'Logout' })).toBeVisible()
  const tab = await context.newPage()
  await tab.goto('/profiles')
  await expect(tab.getByRole('heading', { name: 'PROFILES' })).toBeVisible()
  await page.getByRole('button', { name: 'Logout' }).click()
  await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible()
})

test('7.1b a code cannot be used twice', async ({ page, browser }) => {
  const code = await freshCode()
  const login = async (p: typeof page) => {
    await p.goto('/login')
    await p.getByLabel('Username').fill(panelUsername)
    await p.getByLabel('Password').fill(panelPassword())
    await p.getByLabel('TOTP Code').fill(code)
    await p.getByRole('button', { name: 'Sign in' }).click()
  }
  await login(page)
  await expect(page.getByRole('button', { name: 'Logout' })).toBeVisible()
  const other = await browser.newContext()
  const second = await other.newPage()
  await login(second)
  await expect(second.getByText('Invalid credentials')).toBeVisible()
  await other.close()
})

// The last codes first, so a second run on the same stack (--reuse) still finds an unused one.
const signsIn = async (request: import('@playwright/test').APIRequestContext, recoveryCode: string) =>
  (await request.post('/api/v1/login', { data: { username: panelUsername, password: panelPassword(), recoveryCode } })).status()

test('7.2 a recovery code works once', async ({ request }) => {
  const codes = recoveryCodes()
  expect(codes.length, 'recovery codes found in admin-init.log').toBeGreaterThanOrEqual(10)
  let used = ''
  for (const code of [...codes].reverse().slice(0, 3)) {
    // Without the dashes: the form the hub stores (see 7.2b).
    if ((await signsIn(request, code.replaceAll('-', ''))) === 200) {
      used = code.replaceAll('-', '')
      break
    }
  }
  expect(used, 'a recovery code that signs in').not.toBe('')
  expect(await signsIn(request, used)).toBe(401)
})

test('7.2b a recovery code signs in as "admin init" prints it', async ({ request }) => {
  expect(await signsIn(request, recoveryCodes()[0])).toBe(200)
})
