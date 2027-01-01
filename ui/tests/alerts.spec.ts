import { expect, type Page } from '@playwright/test'
import { createServer } from 'node:http'
import type { AddressInfo } from 'node:net'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { test as base, type Service } from './service'

/** A webhook that keeps what it was sent. */
type Hook = { address: string; status: number; got: { event: string; plan?: string }[] }

const test = base.extend<{ hook: Hook }>({
  // oxlint-disable-next-line no-empty-pattern -- Playwright requires a destructured first argument
  hook: async ({}, use) => {
    const hook: Hook = { address: '', status: 200, got: [] }
    const server = createServer(async (req, res) => {
      let body = ''
      for await (const chunk of req) body += chunk
      hook.got.push(JSON.parse(body))
      res.writeHead(hook.status).end()
    })
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    hook.address = `http://127.0.0.1:${(server.address() as AddressInfo).port}/hooks/s3cret`
    // oxlint-disable-next-line react/rules-of-hooks -- Playwright's use, not React's
    await use(hook)
    server.closeAllConnections()
    server.close()
  },
})

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const section = (page: Page) => page.getByRole('region', { name: 'Alerts' })
const address = (page: Page) => page.getByLabel('Webhook address', { exact: true })

/** Runs a plan whose backup fails in a way that isn't tried again, so the alert is sent at once. */
async function failRun(page: Page, service: Service) {
  service.mount('photos')
  service.rustic(
    'if [ $backup ]; then echo "error: PermissionDenied (persistent) at write, response: Parts { status: 403 }" >&2; exit 1; fi; real "$@"',
  )
  const plan = {
    name: 'Photos',
    folders: [join(service.source, 'photos')],
    exclusions: [],
    storageClass: 'DEEP_ARCHIVE',
  }
  expect((await page.request.post(service.url + '/api/plans', { data: plan })).status()).toBe(201)
  await runAgain(page, service)
}
const runAgain = async (page: Page, service: Service) =>
  expect((await page.request.post(service.url + '/api/plans/1/runs')).status()).toBe(201)

test('a webhook is added, tested, replaced and removed, and its address is never shown', async ({
  page,
  service,
  hook,
}) => {
  await service.setUp(page)
  await page.goto(service.url + '/settings')
  await expect(section(page)).toContainText('Not tried yet')
  await expect(section(page).getByText('Failed run', { exact: true })).toBeVisible()
  await expect(section(page).getByText('Stalled run', { exact: true })).toBeVisible()
  await expect(section(page).getByText('Late plan', { exact: true })).toBeVisible()
  // Events of later versions, and formats that were decided against.
  await expect(section(page)).not.toContainText(/Restore|ntfy|Discord/)
  await expect(section(page).getByRole('button', { name: 'Save' })).toHaveAccessibleDescription(
    'No changes to the webhook.',
  )
  await button(page, 'Send a test alert').click()
  await expect(section(page)).toContainText('Test alert accepted by AWS. Check that it arrived')
  await expect(section(page)).toContainText('Last alert accepted')
  await expect(section(page)).not.toContainText('accepted by the webhook')
  expect(service.aws.emails).toEqual(['Rusticle: test alert'])

  await address(page).fill('ntfy.example')
  await expect(button(page, 'Send a test alert')).toHaveAccessibleDescription('Save the webhook to test it.')
  await page.keyboard.press('Enter')
  await expect(address(page)).toHaveAccessibleDescription(/Enter a full address that starts with https/)
  await address(page).fill(hook.address)
  await section(page).getByRole('button', { name: 'Save' }).click()
  await expect(section(page)).toContainText('Webhook saved. Send a test alert to try it.')
  await expect(address(page)).toHaveValue('')
  await button(page, 'Send a test alert').click()
  await expect(section(page)).toContainText('Test alert accepted by the webhook.')
  expect(hook.got).toMatchObject([{ event: 'test' }])
  await page.reload()
  await expect(button(page, 'Remove the webhook')).toBeVisible()
  expect(await page.content()).not.toContain('s3cret')

  hook.status = 404
  service.aws.refusesAlerts = true
  await button(page, 'Send a test alert').click()
  await expect(section(page)).toContainText('Test alert not accepted: it answered 404. Check the address')
  await expect(section(page)).toContainText(
    'Test alert not accepted: AWS answered with the error AuthorizationError. Test the connection',
  )

  await button(page, 'Remove the webhook').click()
  const dialog = page.getByRole('dialog', { name: 'Remove the webhook?' })
  await expect(dialog.getByRole('button', { name: 'Keep the webhook' })).toBeFocused()
  await dialog.getByRole('button', { name: 'Remove the webhook' }).click()
  await expect(section(page)).toContainText('Webhook removed.')
  await expect(button(page, 'Remove the webhook')).toHaveCount(0)
})

test('an alert that is not accepted shows in the settings and under the bell until one is', async ({
  page,
  service,
  hook,
}) => {
  await service.setUp(page)
  await page.request.put(service.url + '/api/alerts/webhook', { data: { address: hook.address } })
  hook.status = 500
  await page.goto(service.url + '/settings')
  await expect(section(page)).toContainText('Not tried yet')
  await failRun(page, service)
  const failed = section(page).getByRole('alert')
  await expect(failed).toContainText('1 alert could not be delivered', { timeout: 15_000 }) // with the next live update
  await expect(failed).toContainText(
    /Your stored backups are not affected\. The latest alert, about the failed run of Photos, was not accepted on .*: it answered 500\. Check the service/,
  )
  await expect(failed.getByRole('link', { name: 'Open the run' })).toHaveAttribute('href', '/runs/1')
  await button(page, 'Needs attention: 2 items').click() // the failed backup is the other one
  await expect(page.getByRole('dialog', { name: 'Needs attention' })).toContainText('Alerts by webhook fail')
  await page.keyboard.press('Escape')
  await runAgain(page, service)
  await expect(failed).toContainText('2 alerts could not be delivered', { timeout: 15_000 })

  hook.status = 200
  await button(page, 'Send a test alert').click()
  await expect(section(page)).toContainText('Test alert accepted by the webhook.')
  await expect(failed).toHaveCount(0)
  expect(hook.got.map((a) => a.plan)).toEqual(['Photos', 'Photos', undefined])
  expect(service.aws.emails).toEqual(['Rusticle: a backup failed', 'Rusticle: test alert'])
})

test('a phone lists the sections of the settings, and each has its own page', async ({ page, service }) => {
  await service.setUp(page)
  await page.setViewportSize({ width: 360, height: 740 })
  await page.goto(service.url + '/settings')
  await expect(page.getByRole('main').getByRole('listitem').filter({ visible: true })).toHaveText([
    'Connection to AWS',
    'Alerts',
    'Backups',
    'Security',
    'Recovery kit',
  ])
  await page.getByRole('link', { name: 'Alerts' }).click()
  await expect(page).toHaveURL(service.url + '/settings/alerts')
  await expect(section(page)).toContainText('Not tried yet')
  await expect(page.getByRole('region')).toHaveCount(1)
  await page.getByRole('navigation', { name: 'Breadcrumb' }).getByRole('link', { name: 'Settings' }).click()
  await expect(page).toHaveURL(service.url + '/settings')
})

test('alert settings that cannot be read say so', async ({ page, service }) => {
  await service.setUp(page)
  // Without live updates, so that only the button reads the settings again.
  await page.route('**/api/events', (route) => route.abort())
  await page.route('**/api/alerts', (route) => route.abort())
  await page.goto(service.url + '/settings')
  await expect(section(page).getByRole('alert')).toContainText('The alert settings could not be read')
  await page.route('**/api/alerts/test', (route) => route.abort())
  await page.unroute('**/api/alerts')
  await section(page).getByRole('button', { name: 'Try again' }).click()
  await button(page, 'Send a test alert').click()
  await expect(section(page).getByRole('alert')).toContainText('Rusticle could not do this')
})

const at = Date.parse('2026-12-17T06:00:00Z') / 1000
const works = { acceptedAt: at, failures: 0, lastFailure: null }
const fails = {
  acceptedAt: null,
  failures: 2,
  lastFailure: {
    run: 7,
    plan: 'Photos',
    result: 'succeededWithWarnings',
    at,
    problem: 'it answered 404. Check the address, and that the service accepts Rusticle’s JSON body.',
  },
}

for (const colorScheme of ['dark', 'light'] as const) {
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    phone: { width: 360, height: 740 },
  })) {
    test(`alert settings are accessible in ${colorScheme} on ${size}`, async ({ page, service }) => {
      await service.setUp(page)
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      const shot = async (name: string) => {
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
      }
      await page.goto(service.url + '/settings')
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
      await shot('settings-start')
      for (const [name, alerts, answer] of [
        ['alerts-new', { email: { ...works, acceptedAt: null }, webhook: null }, { email: '' }],
        ['alerts-working', { email: works, webhook: works }, { email: '', webhook: '' }],
        [
          'alerts-failing',
          { email: works, webhook: fails },
          {
            email: '',
            webhook: 'it did not answer within 10 seconds. Check the address and that this NAS can reach it.',
          },
        ],
      ] as const) {
        await page.route('**/api/alerts', (route) => route.fulfill({ json: { install: 'rusticle', ...alerts } }))
        await page.route('**/api/alerts/test', (route) => route.fulfill({ json: answer }))
        await page.goto(service.url + '/settings/alerts')
        await expect(section(page).getByRole('heading', { name: 'Email' })).toBeVisible()
        await shot(name)
        await button(page, 'Send a test alert').click()
        await expect(section(page).getByText('Test alert accepted by AWS')).toBeVisible()
        await shot(name + '-tested')
      }
    })
  }
}
