import { expect, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { keyId, secretKey, settingsBlock } from './aws'
import { password, test, type Service } from './service'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const field = (page: Page) => page.getByLabel('Repository password (generated)', { exact: true })
const saved = (page: Page) => page.getByLabel('I saved the recovery kit somewhere other than this NAS')
const heading = (page: Page) => page.getByRole('heading', { level: 1 })

/** Opens setup at the step with the recovery kit. */
async function openKit(page: Page, service: Service, block = settingsBlock) {
  const data = { settingsBlock: block, keyId, secretKey }
  expect(await (await page.request.post(service.url + '/api/connection', { data })).text()).toContain('"passed":true')
  await page.goto(service.url)
  await expect(heading(page)).toHaveText('Save the recovery kit')
}

async function download(page: Page, name: string) {
  const started = page.waitForEvent('download')
  await button(page, name).click()
  const file = await started
  expect(file.suggestedFilename()).toBe('rusticle-recovery-kit.txt')
  return readFileSync(await file.path(), 'utf8')
}

test('setup shows the repository password and ends once the kit is saved', async ({ page, service }) => {
  await service.claim(page)
  await openKit(page, service)
  await expect(field(page)).toHaveAttribute('type', 'password')
  await expect(field(page)).not.toBeEditable()
  await button(page, 'Show Repository password (generated)').click()
  await expect(field(page)).toHaveAttribute('type', 'text')
  const generated = await field(page).inputValue()
  expect(generated).toMatch(/^[A-Z2-7]{26}$/)
  await expect(saved(page)).toBeDisabled()
  await expect(saved(page)).toHaveAccessibleDescription('Download the kit first.')
  await expect(button(page, 'Finish setup')).toHaveAccessibleDescription('Download the kit and confirm you saved it.')

  expect(await download(page, 'Download recovery kit')).toContain(generated)
  await expect(page.getByRole('status').filter({ hasText: 'Downloaded just now' })).toBeVisible()
  await expect(button(page, 'Finish setup')).toHaveAccessibleDescription('Confirm that you saved the kit to finish.')
  expect(await download(page, 'Download again')).toContain(generated)

  // Until it is confirmed, setup starts again at this step, with the same password.
  await page.reload()
  await expect(field(page)).toHaveValue(generated)
  await expect(saved(page)).toBeDisabled()
  await download(page, 'Download recovery kit')
  await saved(page).check()
  await button(page, 'Finish setup').click()
  await expect(heading(page)).toHaveText('Rusticle is ready')
  await expect(heading(page)).toBeFocused()
  await expect(page.getByRole('link', { name: 'Create a plan' })).toHaveAttribute('href', '/plans/new')
  await expect(page.getByText('The other sections open when setup is finished.')).toHaveCount(0)
  await page.getByRole('link', { name: 'Settings' }).click()
  await expect(heading(page)).toHaveText('Settings')
})

test('the password can be copied, also over plain HTTP', async ({ page, service, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await service.claim(page)
  await openKit(page, service)
  const generated = await field(page).inputValue()
  const copied = page.getByRole('status').filter({ hasText: 'Copied' })
  const clipboard = () => page.evaluate(() => navigator.clipboard.readText())
  await button(page, 'Copy password').click()
  await expect(copied).toBeVisible()
  expect(await clipboard()).toBe(generated)

  await page.evaluate(() => navigator.clipboard.writeText(''))
  // Browsers leave the clipboard out of pages that use plain HTTP, except on this computer.
  await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true }))
  await button(page, 'Copy password').click()
  await page.evaluate(() => delete (navigator as { clipboard?: unknown }).clipboard)
  await expect.poll(clipboard).toBe(generated)
  await expect(button(page, 'Copy password')).toBeFocused()

  await page.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })
    document.execCommand = () => false
  })
  await button(page, 'Copy password').click()
  await expect(page.getByText('Show the password and copy it by hand')).toBeVisible()
})

test('going back can keep the connection or change it, which outdates the kit', async ({ page, service }) => {
  await service.claim(page)
  await openKit(page, service)
  await button(page, 'Back').click()
  await expect(page.getByRole('heading', { name: 'Connect to AWS' })).toBeFocused()
  await button(page, 'Keep the saved connection').click()
  await expect(heading(page)).toHaveText('Save the recovery kit')

  await download(page, 'Download recovery kit')
  await saved(page).check()
  // Another tab connects to other storage, and downloads that kit.
  const data = { settingsBlock: settingsBlock.replaceAll('example-', 'another-'), keyId, secretKey }
  await page.request.post(service.url + '/api/connection', { data })
  await page.request.post(service.url + '/api/recovery-kit', { data: {} })
  await button(page, 'Finish setup').click()
  await expect(page.getByRole('status').filter({ hasText: 'This kit is outdated' })).toBeFocused()
  await expect(saved(page)).toBeDisabled()
  expect(await download(page, 'Download recovery kit')).toContain('another-ir-hot')
  await expect(page.getByText('This kit is outdated')).toHaveCount(0)

  await button(page, 'Back').click()
  await page.getByLabel('Settings block').fill(settingsBlock)
  await page.getByLabel('Backup key ID').fill(keyId)
  await page.getByLabel('Backup secret key', { exact: true }).fill(secretKey)
  await button(page, 'Test connection').click()
  await button(page, 'Continue').click()
  expect(await download(page, 'Download recovery kit')).toContain('example-ir-hot')
  // What was typed is kept, except the secret.
  await button(page, 'Back').click()
  await expect(page.getByLabel('Settings block')).toHaveValue(settingsBlock)
  await expect(page.getByLabel('Backup secret key', { exact: true })).toHaveValue('')
})

test('setup finished in another tab leads to the overview', async ({ page, service }) => {
  await service.claim(page)
  await openKit(page, service)
  await service.confirmKit(page)
  await button(page, 'Download recovery kit').click()
  await expect(heading(page)).toHaveText('Nothing is backed up yet')
})

test('setup finished during a connection test leads to the overview', async ({ page, service }) => {
  await service.claim(page)
  await openKit(page, service)
  await button(page, 'Back').click()
  await page.getByLabel('Settings block').fill(settingsBlock)
  await page.getByLabel('Backup key ID').fill(keyId)
  await page.getByLabel('Backup secret key', { exact: true }).fill(secretKey)
  await page.route(
    '**/api/connection',
    async (route) => {
      await service.confirmKit(page)
      const body = 'data: {"error":"the recovery kit is already confirmed"}\n\n' // as the service's own test expects
      await route.fulfill({ contentType: 'text/event-stream', body })
    },
    { times: 1 },
  ) // the overview reads the connection later
  await button(page, 'Test connection').click()
  await expect(heading(page)).toHaveText('Nothing is backed up yet')
})

test('a password that cannot be read says so and can be read again', async ({ page, service }) => {
  await service.claim(page)
  await page.route('**/api/repository-password', (route) => route.abort())
  await openKit(page, service)
  await expect(page.getByRole('alert')).toContainText('The repository password could not be read')
  await page.unroute('**/api/repository-password')
  await button(page, 'Try again').click()
  await expect(field(page)).toBeVisible()
  await page.route('**/api/recovery-kit', (route) => route.abort())
  await button(page, 'Download recovery kit').click()
  await expect(page.getByRole('alert')).toContainText('Rusticle could not do this')
  await expect(saved(page)).toBeDisabled()
})

test('settings download the kit again after the admin password', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url + '/settings')
  const dialog = page.getByRole('dialog', { name: 'Download the recovery kit' })
  const typed = dialog.getByLabel('Admin password', { exact: true })
  const go = dialog.getByRole('button', { name: 'Download the recovery kit' })
  await button(page, 'Download the recovery kit').click()
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused()
  await expect(go).toHaveAccessibleDescription('Enter the admin password.')
  await typed.fill('not the password')
  await go.click()
  await expect(typed).toHaveAccessibleDescription(/That is not the admin password/)
  await expect(typed).toBeFocused()

  // Closing forgets what was typed.
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(button(page, 'Download the recovery kit')).toBeFocused()
  await button(page, 'Download the recovery kit').click()
  await expect(typed).toHaveValue('')
  await typed.fill(password)
  const started = page.waitForEvent('download')
  await page.keyboard.press('Enter')
  expect(readFileSync(await (await started).path(), 'utf8')).toContain('example-ir-hot')
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('status').filter({ hasText: 'Downloaded just now' })).toBeVisible()

  // A session that ended is not a wrong password.
  await button(page, 'Download the recovery kit').click()
  await typed.fill(password)
  await page.context().clearCookies()
  await go.click()
  await expect(heading(page)).toHaveText('Sign in')
})

for (const colorScheme of ['dark', 'light'] as const) {
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    phone: { width: 360, height: 740 },
  })) {
    test(`the recovery kit dialog is accessible in ${colorScheme} on ${size}`, async ({ page, service }) => {
      await service.setUp(page)
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      const check = async (name: string) => {
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`) })
      }
      await page.goto(service.url + (size === 'phone' ? '/settings/recovery-kit' : '/settings'))
      await button(page, 'Download the recovery kit').click()
      const typed = page.getByLabel('Admin password', { exact: true })
      await expect(typed).toBeVisible()
      await check('kit-dialog')
      await typed.fill('not the password')
      await page.keyboard.press('Enter')
      await expect(page.getByText('That is not the admin password')).toBeVisible()
      await check('kit-dialog-wrong')
      for (let n = 0; n < 4; n++) await page.request.post(service.url + '/api/session', { data: { password: 'wrong' } })
      await page.keyboard.press('Enter')
      await expect(page.getByText('Downloading is paused')).toBeVisible()
      await check('kit-dialog-paused')
    })
  }
}
