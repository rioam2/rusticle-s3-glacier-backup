import { expect, type Page } from '@playwright/test'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { keyId, secretKey, settingsBlock } from './aws'
import { password, test } from './service'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const block = (page: Page) => page.getByLabel('Settings block')
const id = (page: Page) => page.getByLabel('Backup key ID')
const secret = (page: Page) => page.getByLabel('Backup secret key', { exact: true })
const checks = (page: Page) => page.getByRole('list', { name: 'Connection checks' }).getByRole('listitem')

test('mistakes are named where they are, and nothing is saved until the test passes', async ({ page, service }) => {
  await service.claim(page)
  await page.goto(service.url)
  // Only one kind of setup is built, so there is no choice and no test object.
  await expect(page.getByRole('heading', { name: 'Connect to AWS' })).toBeVisible()
  await expect(page.getByRole('radio')).toHaveCount(0)
  await expect(page.getByText('This page uses plain HTTP')).toBeVisible()

  await block(page).fill('something else')
  await id(page).fill(keyId)
  await secret(page).fill(secretKey)
  await page.keyboard.press('Enter')
  await expect(block(page)).toBeFocused()
  await expect(block(page)).toHaveAccessibleDescription(/This is not a settings block.*Nothing was saved/)
  await expect(button(page, 'Test connection')).toHaveAccessibleDescription('Fix the settings block to test.')
  await block(page).fill(settingsBlock)

  service.aws.waiting = true
  await button(page, 'Test connection').click()
  await expect(checks(page)).toContainText(['Passed', 'Checking…', 'Waiting', 'Waiting'])
  await expect(button(page, 'Testing…')).toHaveAttribute('aria-busy', 'true')
  await expect(secret(page)).toBeDisabled()
  service.aws.tooPowerful = true
  service.aws.waiting = false
  await expect(checks(page)).toContainText(['Passed', 'Passed', 'Failed', 'Not run'])
  await expect(checks(page).nth(2)).toContainText('This key can thaw archived data')
  await expect(page.getByRole('alert')).toBeFocused()
  await expect(page.getByRole('alert')).toContainText(/This is not the backup key.*Nothing was saved/)
  await expect(button(page, 'Continue')).toHaveAccessibleDescription('The test has to pass to continue.')
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Connect to AWS' })).toBeVisible()

  service.aws.tooPowerful = false
  await block(page).fill(settingsBlock)
  await id(page).fill(keyId)
  await secret(page).fill(secretKey)
  await button(page, 'Test connection').click()
  const works = page.getByRole('status').filter({ hasText: 'Connection works' })
  await expect(works).toContainText('missing write permission may only show at the first backup')
  await expect(works).toBeFocused()
  await button(page, 'Continue').click()
  await expect(page.getByRole('heading', { name: 'Save the recovery kit' })).toBeFocused()
})

test('setup that stopped halfway continues after signing in, and can be left', async ({ page, service }) => {
  await service.claim(page)
  await service.stop()
  await service.start()
  await page.goto(service.url)
  await page.getByLabel('Admin password', { exact: true }).fill(password)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('heading', { name: 'Connect to AWS' })).toBeVisible()
  await button(page, 'Account').click()
  await button(page, 'Sign out').click()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
})

test('a test that is cut off says so', async ({ page, service }) => {
  await service.claim(page)
  await page.goto(service.url)
  await block(page).fill(settingsBlock)
  await id(page).fill(keyId)
  await secret(page).fill(secretKey)
  service.aws.waiting = true
  await button(page, 'Test connection').click()
  await expect(page.getByText('Checking…')).toBeVisible()
  await service.stop('SIGKILL')
  await expect(page.getByRole('alert')).toContainText('Rusticle could not do this')
  await expect(secret(page)).toBeEnabled()
})

test('settings show the connection, and test it again', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url)
  await page.getByRole('link', { name: 'Settings' }).click()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Settings')
  const section = page.getByRole('region', { name: 'Connection to AWS' })
  await expect(section).toContainText(/Connected\. Tested .*\d/)
  await expect(section).toContainText('"region": "eu-north-1"')
  await expect(section).toContainText(keyId)
  expect(await page.content()).not.toContain(secretKey)
  await expect(section.getByRole('button')).toHaveText(['Replace the backup key', 'Test the connection'])

  service.aws.tooPowerful = true
  await button(page, 'Test the connection').click()
  await expect(section).toContainText('The last test failed')
  await expect(page.getByRole('alert')).toContainText(
    /This is not the backup key.*Your stored backups are not affected/,
  )
  await page.reload()
  await expect(section).toContainText('The last test failed')
  service.aws.tooPowerful = false
  await button(page, 'Test the connection').click()
  await expect(section).toContainText('Connected.')
  await expect(page.getByRole('alert')).toHaveCount(0)
  await expect(checks(page)).toContainText(['Passed', 'Passed', 'Passed', 'Not run'])
  await expect(checks(page).nth(3)).toContainText('Test again after the first backup')
})

test('settings that cannot be read say so, and keep what was read before', async ({ page, service }) => {
  await service.setUp(page)
  const unread = page.getByRole('alert').filter({ hasText: 'The settings could not be read' })
  const section = page.getByRole('region', { name: 'Connection to AWS' })
  await page.route('**/api/connection', (route) => route.abort())
  await page.goto(service.url + '/settings')
  await expect(unread).toBeFocused()
  await expect(section).not.toContainText('Connected.')
  await page.unroute('**/api/connection')
  await button(page, 'Try again').click()
  await expect(section).toContainText('Connected.')
  await expect(unread).toHaveCount(0)

  await page.route('**/api/connection', (route) => route.abort())
  await button(page, 'Test the connection').click()
  await expect(unread).toBeVisible()
  await expect(section).toContainText(keyId)
})

const readAt = '2026-12-17T06:00:00Z'
const limits = (failed: boolean) => ({
  lockDays: { values: [90, 90, 180], readAt, failed },
  recoveryDays: { values: [90, 90, 90], readAt, failed },
  missedBackupHours: { values: [48], readAt, failed },
  massDeletion: { values: [500, 24], readAt, failed },
})

for (const colorScheme of ['dark', 'light'] as const) {
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    tablet: { width: 740, height: 900 },
    phone: { width: 360, height: 740 },
  })) {
    test(`settings are accessible in ${colorScheme} on ${size}`, async ({ page, service }) => {
      await service.setUp(page)
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      const unread = { values: null, readAt: null, failed: true }
      for (const [name, change, text] of [
        ['settings', { limits: limits(false) }, '90 / 90 / 180 days'],
        ['settings-limits-failed', { limits: limits(true) }, 'The latest read failed.'],
        ['settings-limits-unknown', { limits: { ...limits(false), massDeletion: unread } }, 'Unknown'],
        [
          'settings-failed',
          {
            limits: limits(true),
            problem: { title: 'Could not reach AWS', text: 'Your stored backups are not affected.' },
          },
          'The last test failed',
        ],
      ] as const) {
        await page.route('**/api/connection', (route) =>
          route.fulfill({ json: { settingsBlock, keyId, testedAt: readAt, problem: null, ...change } }),
        )
        await page.goto(service.url + (size === 'phone' ? '/settings/connection' : '/settings'))
        await expect(page.getByText(text).first()).toBeVisible()
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
        await page.unroute('**/api/connection')
      }
    })
  }
}
