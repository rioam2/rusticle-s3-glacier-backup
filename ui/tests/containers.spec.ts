import { expect, type Page } from '@playwright/test'
import { rmSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { StandInDocker } from './docker'
import { test as base, type Service } from './service'

const test = base.extend<{ docker: StandInDocker }>({
  // oxlint-disable-next-line no-empty-pattern -- Playwright requires a destructured first argument
  docker: async ({}, use) => {
    const docker = new StandInDocker()
    // oxlint-disable-next-line react/rules-of-hooks -- Playwright's use, not React's
    await use(docker)
    docker.stop()
  },
})

const main = (page: Page) => page.getByRole('main')
const button = (page: Page, name: string) => main(page).getByRole('button', { name, exact: true })
const box = (page: Page, name: string) => page.getByRole('checkbox', { name, exact: true })
const stops = (page: Page) => page.getByRole('switch', { name: 'Stop containers during the backup' })

const nas = [
  { name: 'postgres-main', service: 'db' },
  { name: 'app-api', needs: 'db' },
  { name: 'app-metrics', network: 'app-api' },
  { name: 'redis-cache' },
  { name: 'old-wiki', state: 'exited' as const },
  { name: 'socket-proxy', ip: '127.0.0.1' },
]

async function createPlan(page: Page, service: Service, name: string, containers: string[] = []) {
  const res = await page.request.post(service.url + '/api/plans', {
    data: { name, folders: [join(service.source, name)], storageClass: 'DEEP_ARCHIVE', containers },
  })
  expect(res.status()).toBe(201)
}

const allow = async (page: Page, service: Service, endpoint: string | null) =>
  expect((await page.request.put(service.url + '/api/docker', { data: { endpoint } })).status()).toBe(204)

async function start(page: Page, service: Service, plan = 1) {
  const res = await page.request.post(`${service.url}/api/plans/${plan}/runs`)
  expect(res.status()).toBe(201)
  return (await res.json()).id as number
}

const ended = (page: Page, service: Service, run: number) =>
  expect
    .poll(async () => (await (await page.request.get(`${service.url}/api/runs/${run}`)).json()).result)
    .not.toBe('running')

const holdBackups = (service: Service) => {
  service.mount('../hold')
  service.rustic(`while [ $backup ] && [ -e "$(dirname "$0")/hold" ]; do sleep 0.05; done; real "$@"`)
  return () => rmSync(join(service.source, '../hold'), { recursive: true })
}

test('Docker access is off until an endpoint is supplied, tested and saved', async ({ page, service, docker }) => {
  const endpoint = await docker.start(...nas)
  service.mount('appdata')
  await service.setUp(page)
  await page.goto(service.url + '/plans/new')
  await expect(stops(page)).toBeDisabled()
  await expect(stops(page)).toHaveAccessibleDescription(/Docker access is off. Add a Docker endpoint in Settings/)

  await page.goto(service.url + '/settings')
  const section = page.getByRole('region', { name: 'Backups' })
  const toggle = section.getByRole('switch', { name: 'Allow stopping containers' })
  const save = section.getByRole('button', { name: 'Save' })
  const field = section.getByLabel('Docker endpoint')
  await expect(toggle).not.toBeChecked()
  await toggle.check()
  await expect(save).toHaveAccessibleDescription('Enter the Docker endpoint first.')
  await expect(section.getByRole('button', { name: 'Test' })).toHaveAccessibleDescription('Enter the endpoint first.')
  await field.fill('socket-proxy')
  await section.getByRole('button', { name: 'Test' }).click()
  await expect(section.getByRole('alert')).toContainText('such as tcp://socket-proxy:2375')
  await save.click()
  await expect(section.getByText('The Docker endpoint was not saved')).toBeVisible()
  await expect(field).toHaveValue('socket-proxy')

  await field.fill('unix:///var/run/docker.sock')
  await expect(section).toContainText('This looks like the raw Docker socket')
  await field.fill(endpoint)
  await expect(section).not.toContainText('This looks like the raw Docker socket')
  docker.raw = true
  await section.getByRole('button', { name: 'Test' }).click()
  await expect(section).toContainText('Connected. 6 containers visible. Rusticle never stops itself.')
  await expect(section).toContainText('This looks like the raw Docker socket')
  // Both settings of the section are saved at once.
  await section.getByRole('switch', { name: 'Limit upload speed' }).check()
  await section.getByLabel('Speed limit').fill('20')
  await save.click()
  await expect(section).toContainText('Plans can stop containers now.')
  await expect(section).toContainText('The upload limit is 20 Mbit/s.')
  await page.reload()
  await expect(field).toHaveValue(endpoint)

  await createPlan(page, service, 'appdata', ['redis-cache'])
  await page.reload()
  await toggle.uncheck()
  await expect(section).toContainText('Backups fail without it: appdata')
  await save.click()
  await expect(section).toContainText('Rusticle has no access to Docker anymore.')
  await page.goto(service.url + '/plans/1')
  await expect(main(page)).toContainText('Docker access is off, so the backups of this plan fail.')
  await page.goto(service.url + '/plans/1/edit')
  await expect(main(page)).toContainText('The backups of this plan fail until you add a Docker endpoint')
  await stops(page).uncheck()
  await button(page, 'Save changes').click()
  await expect(main(page)).toContainText('Docker access is off, so no containers are stopped.')
})

test('a plan lists the containers to stop, and the run says what became of them', async ({ page, service, docker }) => {
  const endpoint = await docker.start(...nas)
  service.mount('appdata')
  await service.setUp(page)
  await allow(page, service, endpoint)
  await page.goto(service.url + '/plans/new')
  await page.getByLabel('Plan name').fill('Appdata')
  await box(page, join(service.source, 'appdata')).check()
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  await stops(page).check()
  await expect(button(page, 'Create plan')).toHaveAccessibleDescription('Choose a container to stop to continue.')
  await expect(box(page, 'socket-proxy')).toBeDisabled()
  await expect(box(page, 'socket-proxy')).toHaveAccessibleDescription(/stopping it ends this feature/)
  await expect(box(page, 'old-wiki')).toHaveAccessibleDescription('not running, so it is left alone')
  await box(page, 'postgres-main').check()
  await expect(box(page, 'app-metrics')).toHaveAccessibleDescription('running')
  await box(page, 'app-api').check()
  await expect(box(page, 'app-api')).toHaveAccessibleDescription('depends on postgres-main, stopped first')
  await expect(box(page, 'app-metrics')).toHaveAccessibleDescription('shares the network of app-api, so it stops too')
  const limit = page.getByLabel('Longest time stopped')
  await expect(limit).toHaveValue('2')
  await expect(limit).toHaveAccessibleDescription(/ending as succeeded with warnings.* At most 168 hours/)
  for (const wrong of ['', '0', '1.5', '169']) {
    await limit.fill(wrong)
    await expect(limit).toHaveAccessibleDescription(/Enter a whole number of hours from 1 to 168\./)
    await expect(button(page, 'Create plan')).toHaveAccessibleDescription(
      'Correct the longest time stopped to continue.',
    )
  }
  await limit.fill('3')
  const release = holdBackups(service)
  await button(page, 'Create plan and run it now').click()

  await expect(page).toHaveURL(/\/runs\/1$/)
  await expect(main(page)).toContainText(
    /3 stopped since .* They start again as soon as the backup ends, or when the plan’s time limit is over\./,
    {
      timeout: 15_000,
    },
  )
  release()
  await expect(main(page)).toContainText(/3 stopped for \d+ s and restarted\. All were running again/, {
    timeout: 15_000,
  })
  await expect(page.getByLabel('Run log')).toContainText(
    '3 containers stopped for a consistent copy: app-metrics, app-api, postgres-main',
  )

  docker.broken = ['app-api']
  const run = await start(page, service)
  await ended(page, service, run)
  await page.goto(`${service.url}/runs/${run}`)
  await expect(page.getByRole('alert')).toContainText('2 containers did not start again')
  await expect(page.getByRole('alert')).toContainText('app-api: Docker says: port is already allocated.')
  await expect(main(page).getByText('Succeeded', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: /^Needs attention/ }).click()
  await expect(page.getByRole('dialog', { name: 'Needs attention' })).toContainText(
    'Appdata: 2 containers did not start again',
  )

  await page.goto(service.url + '/plans/1')
  await expect(main(page)).toContainText('Stopped for at most 3 hours.')
  docker.containers = docker.containers.filter((c) => c.name !== 'postgres-main')
  await page.goto(service.url + '/plans/1/edit')
  await expect(limit).toHaveValue('3')
  await expect(stops(page)).toBeChecked()
  await expect(box(page, 'postgres-main')).toHaveAccessibleDescription('not found now, so it is skipped')
  await expect(button(page, 'Save changes')).toHaveAccessibleDescription('No changes yet.')
  docker.refuses = true
  await page.reload()
  await expect(main(page)).toContainText('The endpoint refuses to list containers.')
  await expect(box(page, 'postgres-main')).toBeChecked()
  const failed = await start(page, service)
  await ended(page, service, failed)
  await page.goto(`${service.url}/runs/${failed}`)
  await expect(main(page)).toContainText('No container was stopped.')
  await expect(main(page)).toContainText('because the plan stops containers')
})

test('after a crash, the run says that its containers are still stopped until they start', async ({
  page,
  service,
  docker,
}) => {
  const endpoint = await docker.start(...nas)
  service.mount('appdata')
  await service.setUp(page)
  await allow(page, service, endpoint)
  await createPlan(page, service, 'appdata', ['redis-cache'])
  const release = holdBackups(service)
  await start(page, service)
  const redis = () => docker.containers.find((c) => c.name === 'redis-cache')!.state
  await expect.poll(redis).toBe('exited')
  await service.stop('SIGKILL')
  release()
  docker.refuses = true
  await service.start()
  await service.signIn(page)
  await page.goto(service.url + '/runs/1')
  await expect(main(page)).toContainText('Rusticle has not started these again yet: redis-cache.')
  docker.refuses = false
  await expect.poll(redis).toBe('running')
  await page.reload()
  await expect(main(page)).toContainText('1 stopped for')
  await expect(main(page)).not.toContainText('Some containers may still be stopped')
})

/** Plan 2 waits behind plan 1, as if its time had come. */
async function waitBehind(page: Page, service: Service) {
  await start(page, service, 1)
  expect((await page.request.post(service.url + '/api/plans/2/runs')).status()).toBe(202)
  service.due(2, 0)
}

/** Any start makes the service look at the queue, which it also does each minute. */
async function skip(page: Page, service: Service) {
  service.due(2, 5)
  expect((await page.request.post(service.url + '/api/plans/1/runs')).status()).toBe(409)
}

test('a plan that stops containers is skipped or runs late if another backup runs', async ({
  page,
  service,
  docker,
}) => {
  const endpoint = await docker.start(...nas)
  service.mount('appdata', 'photos')
  await service.setUp(page)
  await allow(page, service, endpoint)
  await createPlan(page, service, 'photos')
  await createPlan(page, service, 'appdata', ['redis-cache'])
  const release = holdBackups(service)
  await waitBehind(page, service)
  await page.goto(service.url + '/plans/2')
  await expect(main(page)).toContainText(/If that is after .*, it is skipped until its next time/)
  await expect(main(page)).toContainText('it skips to its next time')
  // Started by hand, it waits as long as it takes.
  await button(page, 'Run now').click()
  await expect(main(page)).not.toContainText('it is skipped until its next time')
  await expect(button(page, 'Run now')).toBeDisabled()

  service.due(2, 0)
  await skip(page, service)
  await expect(page.getByText('Skipped, because another backup was still running')).toBeVisible({ timeout: 15_000 })
  await expect(main(page)).toContainText('No container was stopped, and nothing was uploaded.')
  await page.goto(service.url + '/plans')
  await expect(main(page)).toContainText(
    /Skipped, because another backup was still running\. It starts .*, or run it now/,
  )
  await page.goto(service.url + '/runs')
  await page.getByLabel('Result').selectOption('Cancelled or skipped')
  await expect(page.getByRole('row', { name: /appdata/ })).toContainText('Skipped')

  await page.goto(service.url + '/plans/2/edit')
  const choice = page.getByLabel('If another backup is running at its time')
  await expect(choice).toHaveAccessibleDescription(/It waits for 5 minutes/)
  await stops(page).uncheck()
  await expect(choice).toBeHidden()
  await stops(page).check()
  await box(page, 'redis-cache').check()
  await choice.selectOption('Wait and run late')
  await expect(choice).toHaveAccessibleDescription(/may be in the daytime/)
  await button(page, 'Save changes').click()
  await expect(main(page)).toContainText('it waits and runs late')
  await button(page, 'Run now').click()
  await expect(page.getByText('Waiting for the photos backup', { exact: true })).toBeVisible({ timeout: 15_000 })
  service.due(2, 60)
  expect((await page.request.post(service.url + '/api/plans/1/runs')).status()).toBe(409)
  await page.reload()
  await expect(page.getByText('Waiting for the photos backup', { exact: true })).toBeVisible()
  release()
  // It ran late, an hour after its time.
  await expect
    .poll(async () => (await (await page.request.get(service.url + '/api/runs/3')).json()).result, { timeout: 15_000 })
    .toBe('succeeded')
})

for (const [size, viewport] of Object.entries({
  desktop: { width: 1280, height: 900 },
  phone: { width: 390, height: 844 },
})) {
  for (const colorScheme of ['dark', 'light'] as const) {
    test(`stopping containers is accessible, ${size} ${colorScheme}`, async ({ page, service, docker }) => {
      test.slow()
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      const endpoint = await docker.start(...nas)
      docker.raw = true
      service.mount('appdata', 'photos')
      await service.setUp(page)
      const check = async (path: string, name: string, shown: string) => {
        if (path) await page.goto(service.url + path)
        await expect(main(page).getByText(shown).first()).toBeVisible()
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
      }
      const settings = size === 'phone' ? '/settings/backups' : '/settings'
      await check(settings, 'docker-off', 'Rusticle has no control over your NAS.')
      await check('/plans/new', 'form-docker-off', 'Docker access is off')
      await page.goto(service.url + settings)
      await page.getByRole('switch', { name: 'Allow stopping containers' }).check()
      await page.getByLabel('Docker endpoint').fill(endpoint)
      await button(page, 'Test').last().click()
      await check('', 'docker-raw', 'This looks like the raw Docker socket')
      docker.refuses = true
      await button(page, 'Test').last().click()
      await check('', 'docker-refused', 'Rusticle can’t use this endpoint')
      docker.refuses = false
      await allow(page, service, endpoint)
      await createPlan(page, service, 'appdata', ['postgres-main', 'app-api', 'gone'])
      await check('/plans/1/edit', 'form-containers', 'depends on postgres-main, stopped first')
      await page.getByLabel('Longest time stopped').fill('0')
      await check('', 'form-limit-wrong', 'Enter a whole number of hours')
      await check('/plans/1', 'plan-containers', 'postgres-main')
      const release = holdBackups(service)
      await start(page, service)
      await expect.poll(() => docker.containers[0].state).toBe('exited')
      await check('/runs/1', 'run-containers-stopped', '3 stopped since')
      release()
      await ended(page, service, 1)
      await check('/runs/1', 'run-containers-restarted', 'All were running again')
      docker.broken = ['app-api']
      await ended(page, service, await start(page, service))
      await check('/runs/2', 'run-containers-down', '2 containers did not start again')
      await allow(page, service, null)
      await ended(page, service, await start(page, service))
      await check('/runs/3', 'run-docker-off', 'Turn it on in Settings')
      await check('/plans/1/edit', 'form-containers-off', 'Docker access is off')
      await check(settings, 'docker-off-needed', 'Backups fail without it')

      await allow(page, service, endpoint)
      await page.request.put(service.url + '/api/plans/1', { data: { containers: [] } })
      await createPlan(page, service, 'photos', ['redis-cache'])
      const end = holdBackups(service)
      await waitBehind(page, service)
      await check('/plans/2', 'plan-waits-or-skips', 'it is skipped until its next time')
      await check('/plans', 'plans-waits-or-skips', 'it is skipped until its next time')
      await skip(page, service)
      await check('/plans/2', 'plan-skipped', 'Skipped, because')
      await check('/plans', 'plans-skipped', 'Skipped, because')
      await check('/runs', 'runs-skipped', 'Skipped, because')
      await check('/runs/5', 'run-skipped', 'No container was stopped')
      end()
    })
  }
}
