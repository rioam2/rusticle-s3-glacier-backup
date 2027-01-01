import { expect, type Page } from '@playwright/test'
import { rmSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { test } from './service'

const phone = { width: 360, height: 740 }
const focused = (page: Page) => page.locator(':focus')

test('the app shows the service, and fetches nothing from other sites', async ({ page, service }) => {
  await service.setUp(page)
  const requests: string[] = []
  const complaints: string[] = []
  page.on('request', (r) => requests.push(r.url()))
  page.on('console', (m) => {
    if (m.type() === 'error') complaints.push(m.text())
  })
  for (const path of ['/', '/components.html']) {
    await page.goto(service.url + path)
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    const fonts = await page.evaluate(async () => {
      await document.fonts.ready
      return [...document.fonts].filter((f) => f.status === 'loaded').map((f) => f.family.replaceAll('"', ''))
    })
    expect(fonts).toEqual(expect.arrayContaining(['Source Serif 4', 'IBM Plex Sans']))
  }
  expect(requests.filter((r) => !r.startsWith(service.url + '/'))).toEqual([])
  expect(complaints).toEqual([])

  await page.goto(service.url)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  await expect(page.getByRole('contentinfo')).toContainText('Plain HTTP')
  // Only sections that exist are offered.
  await expect(page.getByRole('navigation').getByRole('link')).toHaveText(['Overview', 'Runs', 'Plans', 'Settings'])
})

test('a lost connection is shown, and clears by itself', async ({ page, service }) => {
  test.slow() // the page waits 12 seconds for an update before it calls the connection lost
  await service.setUp(page)
  await page.goto(service.url)
  const bell = page.getByRole('button', { name: 'Nothing needs attention' })
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  service.pause(true)
  await expect(page.getByText(/Lost connection to Rusticle.*Showing what was on screen at/)).toBeVisible({
    timeout: 15_000,
  })
  await expect(bell).toBeHidden()
  service.pause(false)
  await expect(bell).toBeVisible({ timeout: 10_000 })
  await expect(page.getByText('Lost connection')).toBeHidden()
})

test('a hidden page closes its stream, and opens it again when shown', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  const show = (visible: boolean) =>
    page.evaluate((visible) => {
      Object.defineProperty(document, 'hidden', { value: !visible, configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
    }, visible)
  const closed = page.waitForEvent('requestfailed', (r) => r.url().endsWith('/api/events'))
  await show(false)
  await closed
  const opened = page.waitForRequest('**/api/events')
  await show(true)
  await opened
})

test('a damaged service asks for attention and takes focus', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url)
  await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
  rmSync(join(service.config, 'rusticle.db'))
  await expect(page.getByRole('button', { name: 'Needs attention: 1 item' })).toBeVisible({ timeout: 10_000 })
  await expect(page.getByRole('main').getByRole('alert')).toBeFocused()
})

test('the frame works by keyboard', async ({ page, service }) => {
  await page.goto(service.url + '/components.html')
  const order = [
    'Skip to content',
    'Rusticle',
    'Overview',
    'Runs',
    'Plans',
    'Snapshots',
    'Storage',
    'Settings',
    'Restore · Photos · thawing 58%',
    'Needs attention: 1 item',
    'Account',
  ]
  for (const name of order) {
    await page.keyboard.press('Tab')
    await expect(focused(page)).toHaveAccessibleName(name)
    await expect(focused(page)).toHaveCSS('outline-style', 'solid')
  }
  const account = page.getByRole('dialog', { name: 'Account' })
  await page.keyboard.press('Enter')
  await expect(account).toContainText('Signed in as admin')
  await page.keyboard.press('Tab')
  await expect(focused(page)).toHaveText('Sign out')
  await page.keyboard.press('Escape')
  await expect(account).toBeHidden()
  await expect(focused(page)).toHaveAccessibleName('Account')
  await page.keyboard.press('Shift+Tab')
  const list = page.getByRole('dialog', { name: 'Needs attention' })
  await page.keyboard.press('Enter')
  await expect(list).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(focused(page)).toHaveText('Open plan')
  await page.keyboard.press('Escape')
  await expect(list).toBeHidden()
  await expect(focused(page)).toHaveAccessibleName('Needs attention: 1 item')

  await page.reload()
  await page.keyboard.press('Tab')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('main')).toBeFocused()
})

test('the phone menu opens, closes and returns focus', async ({ page, service }) => {
  await page.setViewportSize(phone)
  await page.goto(service.url + '/components.html')
  const menu = page.getByRole('button', { name: 'Menu' })
  const nav = page.getByRole('navigation', { name: 'Main' })
  await expect(nav).toBeHidden()
  await menu.focus()
  await page.keyboard.press('Enter')
  await expect(nav).toBeVisible()
  await expect(menu).toHaveAttribute('aria-expanded', 'true')
  await nav.getByRole('link', { name: 'Runs' }).focus()
  await page.keyboard.press('Escape')
  await expect(nav).toBeHidden()
  await expect(menu).toBeFocused()
  await menu.click()
  await nav.getByRole('link', { name: 'Plans' }).click()
  await expect(nav).toBeHidden()
})

test('sections are blocked during setup', async ({ page, service }) => {
  await page.goto(service.url + '/components.html?frame=setup')
  const nav = page.getByRole('navigation', { name: 'Main' })
  await expect(nav.getByRole('link', { name: 'Runs' })).toBeDisabled()
  await expect(nav.getByRole('link', { name: 'Runs' })).not.toHaveAttribute('href')
  await expect(nav.getByRole('link', { name: 'Settings' })).toBeEnabled()
})

test('a destructive dialog starts on the safe button and returns focus', async ({ page, service }) => {
  await page.goto(service.url + '/components.html')
  const opener = page.getByRole('button', { name: 'Delete snapshot' }).last()
  const dialog = page.getByRole('dialog', { name: /Delete the Photos snapshot/ })
  for (const close of ['Escape', 'Enter']) {
    await opener.focus()
    await page.keyboard.press('Enter')
    await expect(dialog.getByRole('button', { name: 'Keep snapshot' })).toBeFocused()
    await page.keyboard.press(close)
    await expect(dialog).toBeHidden()
    await expect(opener).toBeFocused()
  }
})

test('a refused form lists its errors and leads to each field', async ({ page, service }) => {
  await page.goto(service.url + '/components.html')
  await page.getByRole('button', { name: 'Save plan' }).click()
  const summary = page.getByRole('alert').filter({ hasText: 'The plan was not saved' })
  await expect(summary).toBeFocused()
  await summary.getByRole('link', { name: 'Enter a plan name.' }).click()
  await expect(page.getByLabel('Required plan name')).toBeFocused()
  await expect(page.getByLabel('Required plan name')).toHaveAccessibleDescription('Enter a plan name.')
})

test('no status but success and current data is green', async ({ page, service }) => {
  await page.goto(service.url + '/components.html')
  const green = await page.getByText('Healthy', { exact: true }).evaluate((e) => getComputedStyle(e).color)
  const chips = page
    .locator('section', { has: page.getByRole('heading', { name: 'Status, chips' }) })
    .locator('span:has(> svg)')
  const words = await chips.evaluateAll(
    (all, green) => all.filter((e) => getComputedStyle(e).color === green).map((e) => e.textContent),
    green,
  )
  expect(words).toEqual(['Succeeded', 'Healthy', 'Data current'])
})

test('reduced motion stops every animation', async ({ page, service }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto(service.url + '/components.html')
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  expect(await page.evaluate(() => document.getAnimations().length)).toBe(0)
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  expect(await page.evaluate(() => document.getAnimations().length)).toBeGreaterThan(0)
})

for (const colorScheme of ['dark', 'light'] as const) {
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    tablet: { width: 740, height: 900 },
    phone,
  })) {
    test(`accessible in ${colorScheme} on ${size}`, async ({ page, service }) => {
      await service.setUp(page)
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      for (const path of ['/', '/components.html', '/components.html?frame=lost', '/components.html?frame=setup']) {
        await page.goto(service.url + path)
        await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
        if (path === '/') await expect(page.getByRole('heading', { name: 'Nothing is backed up yet' })).toBeVisible()
        await expectAccessible(page)
      }
    })
  }
}

test('the storage class error is below the cards', async ({ page, service }) => {
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(service.url + '/components.html')
  const choice = page.getByRole('group', { name: 'Storage class' }).nth(1)
  const card = (await choice.getByRole('radio').last().boundingBox())!
  const error = (await choice.getByText('Choose a storage class.').boundingBox())!
  expect(error.y).toBeGreaterThan(card.y + 100)
})
