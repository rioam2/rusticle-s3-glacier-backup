import { expect, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { keyId, secretKey, settingsBlock } from './aws'
import { password, test, type Service } from './service'

const changed = 'another long password'
const newKeyId = 'AKIAI44QH8DHBEXAMPLE'
const newSecret = 'je7MtGbClwBF/2Zp9Utk/h3yCo8nvbEXAMPLEKEY'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const field = (page: Page, name: string) => page.getByRole('dialog').getByLabel(name, { exact: true })
const signInStatus = async (page: Page, service: Service, typed: string) =>
  (await page.request.post(service.url + '/api/session', { data: { password: typed } })).status()

async function openPassword(page: Page, typed: { current?: string; new?: string; repeated?: string } = {}) {
  await button(page, 'Change the admin password').click()
  await field(page, 'Current password').fill(typed.current ?? password)
  await field(page, 'New password').fill(typed.new ?? changed)
  await field(page, 'Repeat the new password').fill(typed.repeated ?? typed.new ?? changed)
}

async function openKey(page: Page) {
  await button(page, 'Replace the backup key').click()
  await field(page, 'New key ID').fill(newKeyId)
  await field(page, 'New key secret').fill(newSecret)
}

test('changing the password keeps this browser signed in and ends the others', async ({ page, service }) => {
  await service.setUp(page)
  const elsewhere = await page.context().browser()!.newContext()
  const other = await elsewhere.newPage()
  await service.signIn(other)
  await other.goto(service.url)
  await expect(other.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()

  const lost: string[] = []
  await page.exposeFunction('noteLost', () => lost.push('lost'))
  await page.goto(service.url + '/settings')
  await page.evaluate(() =>
    new MutationObserver(() => {
      if (document.body.textContent.includes('Lost connection'))
        (window as unknown as { noteLost: () => void }).noteLost()
    }).observe(document.body, { subtree: true, childList: true }),
  )
  await button(page, 'Change the admin password').click()
  await expect(button(page, 'Cancel')).toBeFocused()
  await expect(button(page, 'Change password')).toHaveAccessibleDescription('Enter the current password.')
  await field(page, 'Current password').fill('not the password')
  await expect(button(page, 'Change password')).toHaveAccessibleDescription('Choose a password to continue.')
  await field(page, 'New password').fill('short')
  await field(page, 'Repeat the new password').fill(changed)
  await expect(field(page, 'New password')).toHaveAccessibleDescription(/This password has 5 characters/)
  await expect(button(page, 'Change password')).toBeDisabled()
  await field(page, 'New password').fill(changed)
  await button(page, 'Change password').click()
  await expect(field(page, 'Current password')).toHaveAccessibleDescription('That is not the current admin password.')
  await expect(field(page, 'Current password')).toBeFocused()

  await field(page, 'Current password').fill(password)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog')).toBeHidden()
  await expect(page.getByRole('status').filter({ hasText: 'Changed. Other browsers are signed out.' })).toBeVisible()
  await expect(button(page, 'Change the admin password')).toBeFocused()

  await expect(other.getByRole('status').filter({ hasText: 'You were signed out' })).toContainText(
    'the admin password may have changed',
    { timeout: 15_000 },
  )
  expect(await signInStatus(other, service, password)).toBe(401)
  expect(await signInStatus(other, service, changed)).toBe(204)
  // By now the stream of the replaced session has ended too, and nobody was told that the connection was lost.
  expect(lost).toEqual([])
  await page.reload()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Settings')
  await elsewhere.close()
})

test('closing the password dialog forgets what was typed', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url + '/settings')
  await openPassword(page)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toBeHidden()
  await button(page, 'Change the admin password').click()
  for (const name of ['Current password', 'New password', 'Repeat the new password'])
    await expect(field(page, name)).toHaveValue('')
  expect(await signInStatus(page, service, password)).toBe(204)
})

test('a reset from the command line signs an open page out', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  execFileSync('../bin/rusticle', ['-config', service.config, 'reset-password'], { input: changed + '\n' })
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Sign in', { timeout: 15_000 })
  await page.getByLabel('Admin password', { exact: true }).fill(changed)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
})

test('a new backup key replaces the old one, with the steps for deleting that', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url + '/settings')
  const section = page.getByRole('region', { name: 'Connection to AWS' })
  const dialog = page.getByRole('dialog')

  // Without a replaced key, the user has to find the old one. The key in use is named.
  await section.getByText('Delete an old backup key in AWS').click()
  await expect(section).toContainText(`Rusticle uses ${keyId}, so keep that one`)
  await expect(section).toContainText('aws iam list-access-keys --user-name rusticle-backup')

  await button(page, 'Replace the backup key').click()
  await expect(dialog.getByText('If the key was stolen, turn it off first')).toBeFocused()
  await expect(button(page, 'Test and replace')).toHaveAccessibleDescription(
    'Enter both parts of the new key to test it.',
  )
  await expect(dialog).toContainText('aws iam create-access-key --user-name rusticle-backup')
  await dialog.getByText('If the key was stolen, turn it off first').click()
  await expect(dialog).toContainText(`--access-key-id ${keyId} --status Inactive`)
  await field(page, 'New key ID').fill(keyId)
  await field(page, 'New key secret').fill(secretKey)
  await button(page, 'Test and replace').click()
  await expect(field(page, 'New key ID')).toBeFocused()
  await expect(field(page, 'New key ID')).toHaveAccessibleDescription(/already uses this key/)

  await field(page, 'New key ID').fill(newKeyId)
  await field(page, 'New key secret').fill(newSecret)
  service.aws.tooPowerful = true
  await button(page, 'Test and replace').click()
  await expect(dialog.getByRole('alert')).toContainText(/This is not the backup key.*Rusticle keeps the current key/)
  await expect(section).toContainText(keyId)

  service.aws.tooPowerful = false
  await button(page, 'Test and replace').click()
  await expect(dialog.getByRole('status').filter({ hasText: 'Connection works' })).toBeFocused()
  for (const command of ['update-access-key', 'delete-access-key'])
    await expect(dialog).toContainText(`aws iam ${command} --user-name rusticle-backup --access-key-id ${keyId}`)
  await button(page, 'Close').click()
  await expect(section).toContainText(newKeyId)
  await expect(section).not.toContainText(keyId)
  await expect(section).toContainText('Connected.')
  expect(await page.content()).not.toContain(newSecret)
})

test('cancelling during the test keeps the old key', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url + '/settings')
  await openKey(page)
  service.aws.waiting = true
  await button(page, 'Test and replace').click()
  await expect(page.getByText('Checking…')).toBeVisible()
  await expect(field(page, 'New key secret')).toBeDisabled()
  const stopped = page.waitForEvent('requestfailed')
  await button(page, 'Cancel').click()
  await stopped
  service.aws.waiting = false
  await button(page, 'Replace the backup key').click()
  await expect(field(page, 'New key secret')).toHaveValue('')
  await page.keyboard.press('Escape')
  // A second test ends after the first one would have.
  await button(page, 'Test the connection').click()
  await expect(page.getByText('Connection works')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Connection to AWS' })).toContainText(keyId)
})

test('the steps name the user from the settings block', async ({ page, service }) => {
  await service.claim(page)
  const block = JSON.stringify({
    ...JSON.parse(settingsBlock),
    user_names: { backup: 'nas-writer', restore: 'nas-reader' },
  })
  await page.request.post(service.url + '/api/connection', { data: { settingsBlock: block, keyId, secretKey } })
  await service.confirmKit(page)
  await page.goto(service.url + '/settings')
  await button(page, 'Replace the backup key').click()
  await expect(page.getByRole('dialog')).toContainText('aws iam create-access-key --user-name nas-writer')
})

for (const colorScheme of ['dark', 'light'] as const) {
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    phone: { width: 360, height: 740 },
  })) {
    test(`the credential dialogs are accessible in ${colorScheme} on ${size}`, async ({ page, service }) => {
      test.slow() // many screens
      await service.setUp(page)
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      const check = async (name: string) => {
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`) })
      }
      const open = (section: string) =>
        page.goto(service.url + (size === 'phone' ? `/settings/${section}` : '/settings'))
      const end = () => page.getByRole('dialog').evaluate((d) => d.scrollTo(0, d.scrollHeight))

      await open('security')
      await button(page, 'Change the admin password').scrollIntoViewIfNeeded()
      await check('password-section')
      await button(page, 'Change the admin password').click()
      await check('password-dialog')
      await page.keyboard.press('Escape')
      await openPassword(page, { current: 'not the password', repeated: 'something else' })
      await page.keyboard.press('Tab')
      await expect(page.getByText('The two passwords differ')).toBeVisible()
      await check('password-dialog-differs')
      await field(page, 'Repeat the new password').fill(changed)
      await page.keyboard.press('Enter')
      await expect(page.getByText('That is not the current admin password')).toBeVisible()
      await check('password-dialog-wrong')
      for (let n = 0; n < 4; n++) await signInStatus(page, service, 'wrong')
      await page.keyboard.press('Enter')
      await expect(page.getByText('Changing the password is paused')).toBeVisible()
      await check('password-dialog-paused')
      await page.route('**/api/password', (route) => route.fulfill({ status: 204 }))
      await page.keyboard.press('Escape')
      await openPassword(page)
      await page.keyboard.press('Enter')
      await expect(page.getByText('Changed. Other browsers are signed out.')).toBeVisible()
      await check('password-changed')

      await open('connection')
      await button(page, 'Replace the backup key').scrollIntoViewIfNeeded()
      await check('key-section')
      await page.getByText('Delete an old backup key in AWS').click()
      await page.getByText('Delete an old backup key in AWS').scrollIntoViewIfNeeded()
      await check('key-section-delete')
      await button(page, 'Replace the backup key').click()
      expect(await page.getByRole('dialog').evaluate((d) => d.scrollTop)).toBe(0)
      await check('key-dialog')
      await page.getByText('If the key was stolen, turn it off first').click()
      await check('key-dialog-stolen')
      await page.getByText('If the key was stolen, turn it off first').click()
      await field(page, 'New key ID').fill(keyId)
      await field(page, 'New key secret').fill(newSecret)
      await page.keyboard.press('Enter')
      await expect(page.getByText('already uses this key')).toBeVisible()
      await check('key-dialog-same')
      await field(page, 'New key ID').fill(newKeyId)
      service.aws.waiting = true
      await page.keyboard.press('Enter')
      await expect(page.getByText('Checking…')).toBeVisible()
      await end()
      await check('key-dialog-testing')
      service.aws.tooPowerful = true
      service.aws.waiting = false
      await expect(page.getByText('This is not the backup key')).toBeVisible()
      await end()
      await check('key-dialog-too-powerful')
      service.aws.tooPowerful = false
      await button(page, 'Test and replace').click()
      await expect(page.getByText('Connection works')).toBeVisible()
      await check('key-replaced')
      await end()
      await check('key-replaced-end')
    })
  }
}
