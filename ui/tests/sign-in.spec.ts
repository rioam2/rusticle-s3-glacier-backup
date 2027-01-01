import { expect, type Page, type Route } from '@playwright/test'
import { chmodSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { keyId, secretKey, settingsBlock } from './aws'
import { password, test } from './service'

const phone = { width: 360, height: 740 }
const code = (page: Page) => page.getByLabel('One-time code')
const newPassword = (page: Page) => page.getByLabel('Admin password', { exact: true })
const confirm = (page: Page) => page.getByLabel('Confirm admin password', { exact: true })
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })

async function connect(page: Page, block = settingsBlock) {
  await page.getByLabel('Settings block').fill(block)
  await page.getByLabel('Backup key ID').fill(keyId)
  await page.getByLabel('Backup secret key', { exact: true }).fill(secretKey)
}

async function signIn(page: Page, typed: string) {
  await newPassword(page).fill(typed)
  await page.keyboard.press('Enter')
}

test('claiming a new install, signing out and signing in', async ({ page, service }) => {
  await page.goto(service.url)
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Enter the one-time code')
  await expect(page.getByText('Set up Rusticle · step 1 of 5')).toBeVisible()
  await expect(page.getByRole('contentinfo')).toContainText('Plain HTTP')
  await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Overview' })).toBeDisabled()
  await expect(page.getByRole('button', { name: /attention|Account|Menu/ })).toHaveCount(0)
  await expect(button(page, 'Continue')).toHaveAccessibleDescription('Enter the one-time code to continue.')

  await code(page).fill('AAAA-AAAA')
  await button(page, 'Continue').click()
  await expect(code(page)).toBeFocused()
  await expect(code(page)).toHaveAccessibleDescription(/That code does not match.*Nothing has been changed/)
  await code(page).fill(service.code.toLowerCase())
  await page.keyboard.press('Enter')

  await expect(page.getByRole('heading', { name: 'Choose the admin password' })).toBeFocused()
  await expect(page.getByRole('status').filter({ hasText: 'Step 2 of 5, Choose the admin password' })).toBeAttached()
  await newPassword(page).fill('8 chars.')
  await confirm(page).fill('8 chars')
  await expect(newPassword(page)).toHaveAccessibleDescription(/This password has 8 characters. Use at least 12./)
  await newPassword(page).fill(password)
  await expect(confirm(page)).toHaveAccessibleDescription('The two passwords differ. Type the same password again.')
  await expect(button(page, 'Continue')).toBeDisabled()

  // Back keeps the code and clears the passwords.
  await button(page, 'Back').click()
  await expect(code(page)).toHaveValue(service.code.toLowerCase())
  await button(page, 'Continue').click()
  await expect(newPassword(page)).toHaveValue('')
  await newPassword(page).fill(password)
  await confirm(page).fill(password)
  await button(page, 'Continue').click()

  await expect(page.getByRole('heading', { name: 'Connect to AWS' })).toBeFocused()
  await expect(page.getByRole('status').filter({ hasText: 'Step 3 of 5, Connect to AWS' })).toBeAttached()
  await expect(button(page, 'Test connection')).toHaveAccessibleDescription(
    'Paste the settings block and enter the backup key to test.',
  )
  await connect(page)
  await button(page, 'Test connection').click()
  await expect(page.getByRole('status').filter({ hasText: 'Connection works' })).toBeVisible()
  await button(page, 'Continue').click()

  await expect(page.getByRole('heading', { name: 'Save the recovery kit' })).toBeFocused()
  await expect(page.getByRole('status').filter({ hasText: 'Step 4 of 5, Save the recovery kit' })).toBeAttached()
  await button(page, 'Download recovery kit').click()
  await page.getByLabel('I saved the recovery kit').check()
  await button(page, 'Finish setup').click()
  await expect(page.getByRole('heading', { name: 'Rusticle is ready' })).toBeFocused()
  await button(page, 'Open the overview').click()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Nothing is backed up yet')

  await button(page, 'Account').click()
  await button(page, 'Sign out').click()
  await expect(newPassword(page)).toBeFocused()
  await expect(page.getByText('You were signed out')).toBeHidden()
  await button(page, 'Forgot the password?').click()
  await expect(page.getByRole('heading', { name: 'Reset the admin password' })).toBeFocused()
  await expect(page.getByText('docker compose exec rusticle rusticle reset-password')).toBeVisible()
  await expect(page.getByText('docker exec -it rusticle rusticle reset-password')).toBeVisible()
  await button(page, 'Back to sign in').click()
  await expect(newPassword(page)).toBeFocused()
  await button(page, 'Show Admin password').click()
  await signIn(page, 'not the password')
  await expect(newPassword(page)).toHaveAccessibleDescription(
    'That password is not correct. Check for a typo and try again.',
  )
  await expect(newPassword(page)).toBeFocused()
  await expect(newPassword(page)).toHaveAttribute('type', 'password')
  await signIn(page, password)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
})

test('sign out is in the phone menu', async ({ page, service }) => {
  await service.setUp(page)
  await page.setViewportSize(phone)
  await page.goto(service.url)
  await expect(button(page, 'Account')).toBeHidden()
  await button(page, 'Menu').click()
  await expect(page.getByText('Signed in as admin').filter({ visible: true })).toBeVisible()
  await button(page, 'Sign out').click()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await expect(button(page, 'Menu')).toHaveCount(0)
})

test('too many wrong passwords pause sign-in until a stated time', async ({ page, service }) => {
  await service.setUp(page)
  await page.context().clearCookies()
  await page.clock.install()
  await page.goto(service.url)
  for (let n = 0; n < 5; n++) await page.request.post(service.url + '/api/session', { data: { password: 'wrong' } })
  await signIn(page, password)
  const notice = page.getByRole('status').filter({ hasText: 'Sign in is paused' })
  await expect(notice).toContainText('Try again in about 5 minutes')
  await expect(notice).toBeFocused()
  await expect(button(page, 'Sign in')).toBeDisabled()
  await expect(button(page, 'Sign in')).toHaveAccessibleDescription(/^Available again at \d\d:\d\d/)
  await page.clock.fastForward('05:00')
  await expect(button(page, 'Sign in')).toBeEnabled()
  await expect(notice).toBeHidden()
})

test('a failed sign-out says so and can be tried again', async ({ page, service }) => {
  await service.setUp(page)
  for (const [size, viewport] of Object.entries({ desktop: { width: 1280, height: 900 }, phone })) {
    await page.setViewportSize(viewport)
    await page.goto(service.url)
    await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
    await button(page, size === 'phone' ? 'Menu' : 'Account').click()
    for (const fail of [(route: Route) => route.fulfill({ status: 500 }), (route: Route) => route.abort()]) {
      await page.route('**/api/session', fail)
      await button(page, 'Sign out').click()
      const error = page.getByRole('alert')
      await expect(error).toContainText(/You are still signed in.*backups are not affected.*try again/)
      await expect(error).toBeFocused()
      await page.unroute('**/api/session')
    }
    await expectAccessible(page)
    if (process.env.SHOTS) await page.screenshot({ path: join(process.env.SHOTS, `${size}-sign-out-failed.png`) })
  }
  await button(page, 'Sign out').click()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
})

test('opening and returning to the page are activity, and the check after a lost stream is not', async ({
  page,
  service,
}) => {
  await service.setUp(page)
  const asked: string[] = []
  page.on('request', (r) => {
    if (r.url().includes('/api/session')) asked.push(new URL(r.url()).search)
  })
  await page.goto(service.url)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  expect(asked).toEqual([''])
  const show = (visible: boolean) =>
    page.evaluate((visible) => {
      Object.defineProperty(document, 'hidden', { value: !visible, configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
    }, visible)
  await show(false)
  expect(asked).toEqual([''])
  await show(true)
  await expect.poll(() => asked).toEqual(['', ''])
  await page.route('**/api/events', (route) => route.abort())
  await show(false)
  asked.length = 0
  await show(true)
  await expect.poll(() => asked).toContain('?passive')
  expect(asked.filter((search) => search === '')).toHaveLength(1)
})

test('a restart signs out without blaming inactivity', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  await service.stop()
  await service.start()
  const notice = page.getByRole('status').filter({ hasText: 'You were signed out' })
  await expect(notice).toContainText('may have restarted', { timeout: 15_000 })
  await expect(notice).not.toContainText('12 hours')
  await signIn(page, password)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
})

test('a session that ended by inactivity says so', async ({ page, service }) => {
  await service.setUp(page)
  // The service's 12 hours are tested in Go. Here it only has to say why the session ended.
  await page.route('**/api/session', (route) => route.fulfill({ json: { state: 'signedOut', ended: 'inactivity' } }))
  await page.goto(service.url)
  await expect(page.getByRole('status').filter({ hasText: 'You were signed out' })).toContainText(
    'after 12 hours with no activity',
  )
})

test('setup finished elsewhere leads to sign in, and a changed code back to the first step', async ({
  page,
  service,
}) => {
  const choose = async () => {
    await code(page).fill(service.code)
    await button(page, 'Continue').click()
    await newPassword(page).fill(password)
    await confirm(page).fill(password)
  }
  await page.goto(service.url)
  await choose()
  await service.stop()
  await service.start()
  await button(page, 'Continue').click()
  await expect(code(page)).toHaveAccessibleDescription(/That code does not match/)
  await choose()
  const other = await page.context().browser()!.newContext()
  await service.setUp(await other.newPage())
  await button(page, 'Continue').click()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Sign in')
  await other.close()
})

test('an encryption key that others can read needs attention', async ({ page, service }) => {
  await service.setUp(page)
  chmodSync(join(service.config, 'encryption.key'), 0o644)
  await page.goto(service.url)
  await button(page, 'Needs attention: 1 item').click()
  await expect(page.getByRole('dialog', { name: 'Needs attention' })).toContainText(
    'The encryption key file is not private',
  )
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
})

test('a service that does not answer is reported', async ({ page, service }) => {
  await page.goto(service.url)
  await code(page).fill(service.code)
  await page.route('**/api/**', (route) => route.abort())
  await button(page, 'Continue').click()
  await expect(page.getByRole('alert')).toContainText('Rusticle could not do this')
  await expect(page.getByRole('alert')).toBeFocused()
  await page.reload()
  await expect(page.getByRole('alert')).toContainText('Rusticle did not answer')
})

for (const colorScheme of ['dark', 'light'] as const) {
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    tablet: { width: 740, height: 900 },
    phone,
  })) {
    test(`setup and sign in are accessible in ${colorScheme} on ${size}`, async ({ page, service }) => {
      test.slow() // many screens
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      const check = async (name: string) => {
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
      }
      await page.goto(service.url)
      await expect(code(page)).toBeVisible()
      await check('setup-1-empty')
      await code(page).fill('AAAA-AAAA')
      await button(page, 'Continue').click()
      await expect(page.getByText('That code does not match')).toBeVisible()
      await check('setup-1-wrong')
      await code(page).fill(service.code)
      await button(page, 'Continue').click()
      await check('setup-2-empty')
      await newPassword(page).fill('8 chars.')
      await confirm(page).focus()
      await expect(page.getByText('This password has 8')).toBeVisible()
      await check('setup-2-short')
      await newPassword(page).fill(password)
      await confirm(page).fill('something else')
      await page.keyboard.press('Tab')
      await expect(page.getByText('The two passwords differ')).toBeVisible()
      await check('setup-2-differs')
      await confirm(page).fill(password)
      await button(page, 'Continue').click()
      await expect(page.getByRole('heading', { name: 'Connect to AWS' })).toBeVisible()
      await check('setup-3-empty')
      await connect(page, settingsBlock.replace('"version":1', '"version":3'))
      await button(page, 'Test connection').click()
      await expect(page.getByText('This settings block is version 3')).toBeVisible()
      await check('setup-3-block-refused')
      await connect(page)
      service.aws.waiting = true
      await button(page, 'Test connection').click()
      await expect(page.getByText('Checking…')).toBeVisible()
      await check('setup-3-testing')
      service.aws.tooPowerful = true
      service.aws.waiting = false
      await expect(page.getByText('This is not the backup key')).toBeVisible()
      await check('setup-3-too-powerful')
      Object.assign(service.aws, { tooPowerful: false, inUse: true })
      await button(page, 'Test again').click()
      await expect(page.getByText('This storage is already in use')).toBeVisible()
      await check('setup-3-in-use')
      service.aws.inUse = false
      await button(page, 'Test again').click()
      await expect(page.getByText('Connection works')).toBeVisible()
      await check('setup-3-passed')
      await button(page, 'Continue').click()
      await expect(page.getByLabel('Repository password (generated)', { exact: true })).toBeVisible()
      await check('setup-4-not-downloaded')
      await button(page, 'Download recovery kit').click()
      await expect(page.getByText('Downloaded just now')).toBeVisible()
      await check('setup-4-not-confirmed')
      await page.getByLabel('I saved the recovery kit').check()
      await check('setup-4-confirmed')
      await button(page, 'Finish setup').click()
      await expect(page.getByText('Setup is complete')).toBeVisible()
      await check('setup-5')
      await button(page, 'Open the overview').click()
      await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
      await button(page, size === 'phone' ? 'Menu' : 'Account').click()
      await check('overview-account')
      await button(page, 'Sign out').click()
      await expect(newPassword(page)).toBeFocused()
      await check('sign-in')
      await button(page, 'Forgot the password?').click()
      await check('sign-in-forgot')
      await button(page, 'Back to sign in').click()
      await signIn(page, 'wrong')
      await expect(page.getByText('That password is not correct')).toBeVisible()
      await check('sign-in-wrong')
      for (let n = 0; n < 4; n++) await page.request.post(service.url + '/api/session', { data: { password: 'wrong' } })
      await signIn(page, password)
      await expect(page.getByText('Sign in is paused')).toBeVisible()
      await check('sign-in-paused')
      for (const ended of ['inactivity', 'unknown']) {
        await page.route('**/api/session', (route) => route.fulfill({ json: { state: 'signedOut', ended } }))
        await page.reload()
        await expect(page.getByText('You were signed out')).toBeVisible()
        await check(`signed-out-${ended}`)
        await page.unroute('**/api/session')
      }
      await page.route('**/api/session', (route) => route.fulfill({ json: { state: 'setup' } }))
      await page.route('**/api/setup/code', (route) =>
        route.fulfill({ status: 429, headers: { 'Retry-After': '60' }, json: { reopensAt: new Date() } }),
      )
      await page.reload()
      await code(page).fill('AAAA-AAAA')
      await button(page, 'Continue').click()
      await expect(page.getByText('Setup is paused')).toBeVisible()
      await check('setup-1-paused')
      await page.route('**/api/**', (route) => route.abort())
      await page.reload()
      await expect(page.getByText('Rusticle did not answer')).toBeVisible()
      await check('no-answer')
    })
  }
}
