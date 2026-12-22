import { apiKey, configPassword, expect, test } from '../helpers'

const web = process.env.CONFIG_URL ?? 'http://config-server-web:8080'
const edited = 'https://api.web-edit.example.invalid'

test('3.4 a value changed in the config web UI reaches the API envmgr reads', async ({ page, request }) => {
  const served = async () =>
    (await request.get(`${web}/config/demo-app/dev?format=env`, { headers: { 'X-Api-Key': apiKey() } })).text()

  await page.goto(web)
  await page.getByRole('textbox', { name: 'Username' }).fill('admin')
  await page.getByRole('textbox', { name: 'Password' }).fill(configPassword())
  await page.getByRole('button', { name: 'Sign in' }).click()
  await page.getByRole('main').getByText('demo-app').click()
  await page.getByRole('button', { name: 'Editor' }).first().click()
  await expect(page.getByRole('option', { name: /^dev\.json/ })).toHaveAttribute('aria-selected', 'true')

  const editor = page.locator('.cm-content').first()
  await expect(editor).toContainText('MY_API_URL')
  const original = (await editor.locator('.cm-line').allTextContents()).join('\n')
  const save = async (text: string) => {
    await editor.click()
    await page.keyboard.press('Control+A')
    // insertText: typing would let the editor add its own closing brackets.
    await page.keyboard.insertText(text)
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: 'Save' })).toBeDisabled()
  }
  try {
    await save(original.replace('https://api.dev.example.invalid', edited))
    await expect.poll(served).toContain(edited)
  } finally {
    await save(original)
  }
  await expect.poll(served).toContain('https://api.dev.example.invalid')
})
