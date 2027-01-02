import { expect, type Page } from '@playwright/test'
import { chmodSync, readFileSync, rmSync, truncateSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { test, type Service } from './service'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const link = (page: Page, name: string) => page.getByRole('link', { name, exact: true })
const heading = (page: Page) => page.getByRole('heading', { level: 1 })
const folder = (page: Page, name: string) => page.getByRole('checkbox', { name: new RegExp(`/${name}$`) })
const main = (page: Page) => page.getByRole('main')

/** Creates a plan without the form, and returns its number. */
async function createPlan(page: Page, service: Service, name: string, folders: string[], exclusions: string[] = []) {
  const res = await page.request.post(service.url + '/api/plans', {
    data: { name, folders: folders.map((f) => join(service.source, f)), exclusions, storageClass: 'DEEP_ARCHIVE' },
  })
  expect(res.status()).toBe(201)
  return (await res.json()).id as number
}

async function backUp(page: Page, service: Service, plan: number) {
  const { id } = await (await page.request.post(`${service.url}/api/plans/${plan}/runs`)).json()
  await expect
    .poll(async () => (await (await page.request.get(`${service.url}/api/runs/${id}`)).json()).result)
    .not.toBe('running')
  return id as number
}

const holdBackups = (service: Service) => {
  service.mount('../hold')
  service.rustic(`while [ $backup ] && [ -e "$(dirname "$0")/hold" ]; do sleep 0.05; done; real "$@"`)
  return () => rmSync(join(service.source, '../hold'), { recursive: true })
}

test('a user creates a plan and runs a backup', async ({ page, service }) => {
  service.mount('documents', 'photos')
  await service.setUp(page)
  const release = holdBackups(service)
  await page.goto(service.url)
  await link(page, 'Plans').first().click()
  await expect(page.getByRole('heading', { name: 'No plans yet' })).toBeVisible()
  await link(page, 'Create a plan').click()

  const start = button(page, 'Create plan and run it now')
  await expect(start).toHaveAccessibleDescription(
    'Enter a plan name, pick a folder and choose a storage class to continue.',
  )
  for (const option of await page.getByRole('radio').all()) await expect(option).not.toBeChecked()
  await page.getByLabel('Plan name').fill('Documents')
  await folder(page, 'documents').check()
  await page.getByLabel('Exclusions').fill('*.tmp')
  await expect(start).toHaveAccessibleDescription('Choose a storage class to continue.')
  await expect(page.getByRole('radio', { name: 'Flexible Retrieval' })).toBeDisabled() // not in the settings block
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  await expect(page.getByRole('radio', { name: 'Deep Archive' })).toHaveAccessibleDescription(/180 days/)
  await expect(page.getByLabel('Repeats')).toHaveValue('nightly')
  await expect(page.getByLabel('Time')).toHaveValue('02:00')
  await start.click()

  await expect(page).toHaveURL(/\/runs\/1$/)
  await expect(heading(page)).toHaveText('Documents')
  await expect(main(page).getByText('Running', { exact: true })).toBeVisible()
  await expect(button(page, 'Backup · Documents · running')).toBeVisible()
  release()
  // The page follows the run by itself.
  await expect(main(page).getByText('Succeeded', { exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(main(page).getByText('1 scanned, 1 new or changed')).toBeVisible()
  await expect(button(page, 'Backup · Documents · running')).toHaveCount(0)

  await link(page, 'Plans').first().click()
  await expect(link(page, 'Documents')).toBeVisible()
  await expect(main(page).getByText('Succeeded', { exact: true })).toBeVisible()
  await expect(page.getByText(/Healthy|retention/i)).toHaveCount(0) // later tickets
  await link(page, 'Documents').click()
  await button(page, 'Run now').click()
  await expect(page).toHaveURL(/\/runs\/2$/)
})

test('a folder of another plan and other storage classes can not be chosen', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  await page.goto(service.url + '/plans/new')
  await expect(folder(page, 'photos')).toBeDisabled()
  await expect(folder(page, 'photos')).toHaveAccessibleDescription(
    'Already in plan Photos. A folder belongs to one plan.',
  )
  await expect(page.getByRole('radio', { name: 'Instant Retrieval' })).toBeDisabled()
  await expect(page.getByText('For now, all plans use the same storage class. Yours use Deep Archive.')).toBeVisible()
  await expect(page.getByText(':/source/photos:ro')).toHaveCount(0)
  await button(page, 'Folder not listed? Show how to mount it').click()
  await expect(page.getByText(':/source/photos:ro')).toBeVisible()
})

test('mistakes show at their fields and nothing is lost', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  await page.goto(service.url + '/plans/new')
  await page.getByLabel('Plan name').fill('Notes')
  await folder(page, 'documents').check()
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  await page.getByLabel('Exclusions').fill('*.tmp\n[abc')
  await button(page, 'Create plan').click()
  await expect(page.getByLabel('Exclusions')).toHaveAccessibleDescription(/Line 2 is not a valid pattern: \[abc\./)
  await expect(page.getByRole('alert')).toBeFocused()
  await page.getByLabel('Exclusions').fill('*.tmp')
  await page.getByLabel('Plan name').fill('photos')
  await button(page, 'Create plan').click()
  await expect(page.getByLabel('Plan name')).toHaveAccessibleDescription(/A plan called Photos already exists/)
  await page.getByLabel('Plan name').fill('Notes')

  rmSync(join(service.source, 'documents'), { recursive: true })
  await button(page, 'Create plan').click()
  await expect(page.getByText(/Could not create the plan: .*\/documents is missing/)).toBeVisible()
  await expect(page.getByLabel('Plan name')).toHaveValue('Notes')
  service.mount('documents')
  await button(page, 'Try again').click()
  await expect(heading(page)).toHaveText('Notes')
  await expect(main(page).getByText('No backup has run yet')).toBeVisible()
})

test('a plan is edited, also while one of its folders is missing', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  rmSync(join(service.source, 'photos'), { recursive: true })
  await page.goto(service.url + '/plans/1')
  await link(page, 'Edit plan').first().click()
  await expect(heading(page)).toHaveText('Edit Photos')
  await expect(button(page, 'Save changes')).toHaveAccessibleDescription('No changes yet.')
  await expect(page.getByRole('radio')).toHaveCount(0)
  await expect(folder(page, 'photos')).toBeChecked()
  await expect(page.getByText('Not mounted now')).toBeVisible()
  await folder(page, 'documents').check()
  await page.getByLabel('Plan name').fill('Pictures')
  await button(page, 'Save changes').click()
  await expect(heading(page)).toHaveText('Pictures')
  await expect(main(page).getByText(join(service.source, 'documents'), { exact: true })).toBeVisible()
})

test('a plan waits for the backup ahead of it, and says so', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  await createPlan(page, service, 'Documents', ['documents'])
  const release = holdBackups(service)
  await page.goto(service.url + '/plans')
  await page.request.post(service.url + '/api/plans/1/runs')
  await button(page, 'Run now').last().click()
  await expect(page).toHaveURL(/\/plans\/2$/)
  await expect(main(page).getByText('Queued', { exact: true })).toBeVisible()
  await expect(button(page, 'Run now').first()).toHaveAccessibleDescription(
    'Already queued behind the Photos backup. It starts by itself.',
  )
  await page.goto(service.url + '/plans')
  await expect(page.getByText('Waiting for the Photos backup to finish. It starts by itself')).toBeVisible()
  await expect(page.getByText(/^Queued since /)).toBeVisible()
  await expect(button(page, 'Run now').first()).toHaveAccessibleDescription('Already running.')
  await page.waitForTimeout(1000) // a shorter wait is not mentioned
  release()
  // The page follows the queue by itself.
  await expect(main(page).getByText('Succeeded', { exact: true })).toHaveCount(2, { timeout: 20_000 })
  await expect(button(page, 'Run now').last()).toBeEnabled()
  // How long it waited stays with the run.
  for (const path of ['/plans/2', '/runs/2']) {
    await page.goto(service.url + path)
    await expect(main(page).getByText(/, after \d+ s queued behind Photos$/)).toBeVisible()
  }
  await page.goto(service.url + '/runs/1')
  await expect(main(page).getByText('Started', { exact: true })).toBeVisible()
  await expect(main(page).getByText(/queued/)).toHaveCount(0)
})

test('a plan that joins the queue shows it without a reload', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  await createPlan(page, service, 'Documents', ['documents'])
  const release = holdBackups(service)
  await page.request.post(service.url + '/api/plans/1/runs')
  await page.goto(service.url + '/plans')
  await expect(main(page).getByText('Running', { exact: true })).toBeVisible()
  await page.request.post(service.url + '/api/plans/2/runs')
  await expect(main(page).getByText('Queued', { exact: true })).toBeVisible({ timeout: 15_000 })
  release()
})

test('a schedule is chosen and shown in the time zone of the container', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await service.stop()
  service.zone = 'Pacific/Kiritimati' // 14 hours ahead, all year
  await service.start()
  await service.signIn(page)
  await page.goto(service.url + '/plans/new')
  await page.getByLabel('Plan name').fill('Photos')
  await folder(page, 'photos').check()
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  await expect(page.getByLabel('Day')).toHaveCount(0)
  await page.getByLabel('Repeats').selectOption('Weekly')
  await page.getByLabel('Day').selectOption('Saturday')
  await page.getByLabel('Time').fill('')
  await expect(button(page, 'Create plan')).toHaveAccessibleDescription('Enter a time to continue.')
  await page.getByLabel('Time').fill('03:00')
  await expect(page.getByText('Saturdays at 03:00')).toBeVisible()
  const caption = main(page).getByText(
    /^Times use the container’s time zone, UTC\+14:00\. Next backup: Sat, .* 03:00 AM\.$/,
  )
  await expect(caption).toBeVisible()
  const next = (await caption.textContent())!.match(/Next backup: (.*)\.$/)![1]
  await button(page, 'Create plan').click()
  // The service agrees with the form about when that is.
  await expect(main(page).getByText(`The first backup starts ${next}`)).toBeVisible()
  await expect(main(page).getByText(/every Saturday at 03:00 to Deep Archive/)).toBeVisible()
  await link(page, 'Plans').first().click()
  await expect(main(page).getByText('Weekly, Saturday 03:00')).toBeVisible()
  await expect(main(page).getByText(new RegExp(`^Next ${next}, in \\d`))).toBeVisible()

  await page.goto(service.url + '/plans/1/edit')
  await expect(button(page, 'Save changes')).toHaveAccessibleDescription('No changes yet.')
  await expect(page.getByLabel('Day')).toHaveValue('6')
  await page.getByLabel('Repeats').selectOption('Nightly')
  await button(page, 'Save changes').click()
  await expect(main(page).getByText('Nightly at 03:00')).toBeVisible()
})

test('a plan is disabled and enabled again', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  await page.goto(service.url + '/plans/1')
  const enabled = page.getByRole('switch', { name: 'Enabled' })
  await expect(enabled).toBeChecked()
  await enabled.click()
  await expect(enabled).not.toBeChecked()
  await expect(main(page).getByText('This plan is disabled and is not protecting new changes')).toBeVisible()
  await expect(button(page, 'Run now').first()).toHaveAccessibleDescription(/Enable it first/)
  // Editing something else leaves it off.
  await page.goto(service.url + '/plans/1/edit')
  await page.getByLabel('Plan name').fill('Pictures')
  await button(page, 'Save changes').click()
  await expect(heading(page)).toHaveText('Pictures')
  await expect(enabled).not.toBeChecked()

  await link(page, 'Plans').first().click()
  await expect(main(page).getByText('Disabled', { exact: true })).toBeVisible()
  await expect(main(page).getByText('Will not run')).toBeVisible()
  await expect(button(page, 'Run now')).toHaveCount(0)
  await page.route('**/api/plans/1', (route) => route.abort())
  await button(page, 'Enable plan').click()
  await expect(page.getByRole('alert')).toContainText('Rusticle could not do this')
  await page.unroute('**/api/plans/1')
  for (const [json, reason] of [
    [{ error: 'save the recovery kit first' }, 'Save the recovery kit first.'],
    [{ errors: { folders: 'That folder is already in plan Media.' } }, 'That folder is already in plan Media.'],
    [{ missing: '/source/photos' }, '/source/photos is missing.'],
  ] as const) {
    await page.route('**/api/plans/1', (route) => route.fulfill({ status: 400, json }))
    await button(page, 'Enable plan').click()
    await expect(page.getByRole('alert')).toContainText('Could not enable the plan')
    await expect(page.getByRole('alert')).toContainText(`${reason} Nothing was changed`)
    await page.unroute('**/api/plans/1')
  }
  await button(page, 'Enable plan').click()
  await expect(button(page, 'Run now')).toBeEnabled()
})

test('a large first backup warns about what it holds up', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  truncateSync(join(service.source, 'photos/file'), 1.84e12) // takes no space
  let scans = 0
  page.on('request', (r) => (scans += Number(r.url().includes('/api/sources/size'))))
  await page.goto(service.url + '/plans/new')
  await folder(page, 'documents').check()
  await expect(main(page).getByText('Up to 9 B. Other plans wait while it runs.')).toBeVisible()
  const warning = main(page).getByRole('status').filter({ hasText: 'The first upload is large' })
  await expect(warning).toHaveCount(0)
  await folder(page, 'photos').check()
  await expect(warning).toContainText('about 1.8 TB')
  // The service reads every file for this, so it is asked once for each choice.
  expect(scans).toBe(2)
  await folder(page, 'photos').uncheck()
  await expect(warning).toHaveCount(0)
  await folder(page, 'photos').check()
  await expect(warning).toBeVisible()
  expect(scans).toBe(2)
  for (const text of ['every other plan waits', '3.4 days', 'missed-backup alarm', 'run them first'])
    await expect(warning).toContainText(text)

  await createPlan(page, service, 'Photos', ['photos'])
  await page.route('**/api/connection', async (route) => {
    const connection = await (await route.fetch()).json()
    connection.limits.missedBackupHours = { values: [26], readAt: null, failed: false }
    await route.fulfill({ json: connection })
  })
  await page.goto(service.url + '/plans/1')
  await expect(warning).toContainText('your 26-hour missed-backup window')
  await page.goto(service.url + '/plans/1/edit')
  await expect(warning).toContainText('about 1.8 TB')
  // Once the upload has begun, measuring would only slow it down.
  const release = holdBackups(service)
  await page.request.post(service.url + '/api/plans/1/runs')
  scans = 0
  for (const path of ['/plans/1', '/plans/1/edit']) {
    // The page asks for this at the same time as it would for the size.
    await Promise.all([page.waitForResponse('**/api/connection'), page.goto(service.url + path)])
    await expect(
      main(page)
        .getByText(/photos/)
        .first(),
    ).toBeVisible()
  }
  expect(scans).toBe(0)
  truncateSync(join(service.source, 'photos/file'), 10)
  release()
  await page.goto(service.url + '/plans/1')
  await expect(main(page).getByText('Succeeded').first()).toBeVisible({ timeout: 20_000 })
  truncateSync(join(service.source, 'photos/file'), 1.84e12)
  for (const [path, shown] of [
    ['/plans/1', 'Latest backup'],
    ['/plans/1/edit', 'No changes yet.'],
  ]) {
    await page.goto(service.url + path)
    await expect(main(page).getByText(shown)).toBeVisible()
    await expect(warning).toHaveCount(0) // only the first one uploads everything
  }
  expect(scans).toBe(0)
})

test('a failed run says what happened and what to do', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  service.rustic(`[ -z "$backup" ] || { echo 'error: it broke' >&2; exit 1; }; real "$@"`)
  await backUp(page, service, 1)
  await page.goto(service.url + '/plans/1')
  await expect(page.getByRole('alert')).toContainText('The backup failed')
  await expect(page.getByRole('alert')).toContainText('Your stored backups are not affected')
  await link(page, 'See the run').first().click()
  await expect(main(page).getByText('ERROR it broke')).toBeVisible()
})

test('a failed backup shows when it is tried again, and which tries belong together', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  service.rustic(`[ -z "$backup" ] || { echo 'error: it broke' >&2; exit 1; }; real "$@"`)
  await backUp(page, service, 1)
  await page.goto(service.url + '/plans')
  await expect(main(page).getByText(/The backup failed.* Rusticle tries again /)).toBeVisible()
  await page.goto(service.url + '/plans/1')
  await expect(page.getByRole('alert')).toContainText('Rusticle also tries again by itself')
  await expect(main(page).getByText(/, retry 1 of 3$/)).toBeVisible()
  for (let n = 0; n < 3; n++) await backUp(page, service, 1)
  await page.goto(service.url + '/runs/4')
  await expect(main(page).getByText('Retry 3 of 3', { exact: true })).toBeVisible()
  await expect(page.getByRole('alert')).toContainText('All 3 retries failed.')
  await expect(page.getByRole('alert')).not.toContainText('tries again')
  await expect(main(page).locator('a[href^="/runs/"]')).toHaveCount(3)
  await main(page).locator('a[href="/runs/1"]').click()
  await expect(main(page).getByText(/, this run$/)).toBeVisible()
  await expect(main(page).getByText(/^Retry/)).toHaveCount(0)
  await backUp(page, service, 1)
  await page.goto(service.url + '/runs/5')
  await expect(main(page).getByText(/^Retry/)).toHaveCount(0) // a new count
  await expect(main(page).getByText(/Next: .*, retry 1 of 3\./)).toBeVisible()
})

/** Shows run 1 as the service would after an hour without progress. */
async function stall(page: Page) {
  const now = Date.now()
  const stalledSince = Math.floor(now / 1000) - 3900
  await page.route(/\/api\/(plans|runs\/1)$/, async (route) => {
    const json = await (await route.fetch()).json()
    const run = json.plans ? json.plans[0].runs[0] : json
    Object.assign(run, { startedAt: stalledSince - 600, stalledSince })
    await route.fulfill({ json })
  })
  const state = {
    status: 'ok',
    rustic: '0.12.0',
    attention: [],
    time: new Date(now).toISOString(),
    running: [
      {
        id: 1,
        name: 'Appdata',
        startedAt: stalledSince - 600,
        stalled: true,
        cancelled: false,
        progress: { step: 2, done: 4e9, total: 9e9, uploaded: 1e9, remaining: null, lines: 3 },
      },
    ],
    queued: [2],
    lastEnded: 0,
  }
  await page.addInitScript((data) => {
    window.EventSource = class {
      onmessage?: (e: { data: string }) => void
      timer = setInterval(() => this.onmessage?.({ data }), 200)
      close() {
        clearInterval(this.timer)
      }
    } as never
  }, JSON.stringify(state))
}

test('a stalled backup says since when, and what waits behind it', async ({ page, service }) => {
  service.mount('appdata', 'photos')
  await service.setUp(page)
  await createPlan(page, service, 'Appdata', ['appdata'])
  await createPlan(page, service, 'Photos', ['photos'])
  holdBackups(service)
  await page.request.post(service.url + '/api/plans/1/runs')
  await page.request.post(service.url + '/api/plans/2/runs')
  await stall(page)
  await page.goto(service.url + '/plans')
  await expect(
    main(page).getByText(/The backup has made no progress since .*\. Your stored backups are not affected\./),
  ).toBeVisible()
  await expect(main(page).getByText('Stalled · 1 h', { exact: true })).toBeVisible()
  await expect(button(page, 'Run now').first()).toHaveAccessibleDescription('Already running.')
  await expect(button(page, 'Backup · Appdata · stalled')).toBeVisible()
  await page.goto(service.url + '/runs/1')
  await expect(main(page).getByText('Stalled · 1 h', { exact: true })).toBeVisible()
  await expect(main(page).getByText('No progress for 1 h 5 min')).toBeVisible()
  await expect(main(page).getByRole('definition').filter({ hasText: 'Photos' }).first()).toBeVisible()
  await expect(button(page, 'Cancel run')).toHaveCount(1)
  await page.unrouteAll({ behavior: 'ignoreErrors' }) // the service stops first
})

test('an interrupted backup shows whether Rusticle caught up', async ({ page, service }) => {
  service.mount('appdata')
  await service.setUp(page)
  await createPlan(page, service, 'Appdata', ['appdata'])
  const release = holdBackups(service)
  await page.request.post(service.url + '/api/plans/1/runs')
  await service.stop('SIGKILL')
  await service.start()
  await service.signIn(page)
  await page.goto(service.url + '/runs/1')
  await expect(main(page).getByText('Rusticle queued the plan again.')).toBeVisible()
  await expect(button(page, 'Run plan now')).toHaveAccessibleDescription('Already running.')
  release()
  await expect(main(page).getByText('The container stopped, and Rusticle caught up')).toBeVisible({ timeout: 15_000 })
  await expect(main(page).locator('a[href="/runs/2"]')).toContainText('Succeeded')
  await expect(button(page, 'Run plan now')).toHaveCount(0)
})

test('files that could not be read are listed and can be downloaded', async ({ page, service }) => {
  test.skip(process.getuid?.() === 0, 'root can read everything')
  service.mount('photos', 'photos/private')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  const secret = join(service.source, 'photos/private/file')
  chmodSync(secret, 0)
  await page.goto(`${service.url}/runs/${await backUp(page, service, 1)}`)
  await expect(main(page).getByText('Succeeded with warnings')).toBeVisible()
  await expect(main(page).getByText(secret, { exact: true })).toBeVisible()
  await expect(main(page).getByText('Permission denied', { exact: true })).toBeVisible()
  const started = page.waitForEvent('download')
  await button(page, 'Download the list').click()
  expect(readFileSync(await (await started).path(), 'utf8')).toBe(`${secret}\tPermission denied\n`)
})

test('pages say when something is missing or can not be read', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url + '/plans/7')
  await expect(heading(page)).toHaveText('No such plan')
  await page.goto(service.url + '/runs/7')
  await expect(heading(page)).toHaveText('No such run')
  await page.goto(service.url + '/plans/new')
  await expect(page.getByText('No folders are mounted')).toBeVisible()
  await expect(page.getByText(':/source/photos:ro')).toBeVisible()
  let failed = 0
  await page.route('**/api/plans', (route) => {
    failed++
    return route.abort()
  })
  const noPlans = () => expect(page.getByRole('alert')).toContainText('Could not load plans')
  // An update that comes while the page still reads would not make it read again.
  await page.route('**/api/events', (route) => noPlans().then(() => route.continue()), { times: 1 })
  await page.goto(service.url + '/plans')
  await noPlans()
  await expect.poll(() => failed).toBe(2) // the first live update makes the page read again
  await page.unroute('**/api/plans')
  await button(page, 'Try again').click()
  await expect(page.getByRole('heading', { name: 'No plans yet' })).toBeVisible()
})

test('a refusal without a field shows its reason', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await page.goto(service.url + '/plans/new')
  await expect(page.getByLabel('Exclusions')).toHaveAccessibleDescription(/\.rusticle-config-folder/)
  await page.getByLabel('Plan name').fill('Photos')
  await folder(page, 'photos').check()
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  await page.getByLabel('Exclusions').fill('x'.repeat(70_000))
  await button(page, 'Create plan').click()
  await expect(page.getByRole('alert')).toContainText('at most 64 KB')
  await expect(page.getByRole('alert')).toContainText('stored backups are not affected')
  await expect(page.getByLabel('Plan name')).toHaveValue('Photos')
  await page.getByLabel('Exclusions').fill('')
  await button(page, 'Create plan').click()
  await expect(heading(page)).toHaveText('Photos')

  // The same start is refused after creating a plan, and from the list.
  await page.route('**/api/plans/*/runs', (route) =>
    route.fulfill({ status: 409, json: { error: 'save the recovery kit first' } }),
  )
  await page.goto(service.url + '/plans/new')
  await page.getByLabel('Plan name').fill('Documents')
  await folder(page, 'documents').check()
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  await button(page, 'Create plan and run it now').click()
  const notice = main(page).getByRole('status').filter({ hasText: 'did not start' })
  await expect(notice).toContainText('Save the recovery kit first.')
  await page.goto(service.url + '/plans')
  await button(page, 'Run now').last().click()
  await expect(notice).toContainText('Save the recovery kit first. Your stored backups are not affected.')
})

test('a server error claims nothing about what was changed', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await page.goto(service.url + '/plans/new')
  await page.getByLabel('Plan name').fill('Photos')
  await folder(page, 'photos').check()
  await page.locator('label', { hasText: 'Deep Archive' }).click()
  const broken = { status: 500, json: { error: 'the service could not do this; its log says why' } }
  await page.route('**/api/plans', (route) =>
    route.request().method() === 'POST' ? route.fulfill(broken) : route.continue(),
  )
  await button(page, 'Create plan').click()
  await expect(page.getByRole('alert')).toContainText('read its log')
  await expect(page.getByRole('alert')).not.toContainText('Nothing was changed')
  await page.unroute('**/api/plans')
  await page.route('**/api/plans/*/runs', (route) => route.fulfill(broken))
  await button(page, 'Create plan and run it now').click()
  await expect(page.getByText('its backup may not have started')).toBeVisible()
  await expect(link(page, 'Open plan')).toBeVisible()
})

test('unread files show a reason only if rustic gave one, and fit on a phone', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await createPlan(page, service, 'Photos', ['photos'])
  const long = '/source/photos/' + 'a-long-folder-name/'.repeat(8) + 'file'
  const warn = (text: string) => service.rustic(`real "$@"; [ -z "$backup" ] || { echo '${text}' >&2; exit 3; }`)
  warn(JSON.stringify({ message_type: 'error', error: { message: 'Error: Failed' }, during: 'archival', item: long }))
  await page.goto(`${service.url}/runs/${await backUp(page, service, 1)}`)
  for (const text of [long, 'rustic gave no reason']) {
    const item = main(page).getByText(text, { exact: true })
    await item.scrollIntoViewIfNeeded()
    await expect(item).toBeInViewport({ ratio: 1 })
  }
  await expect(page.getByText('container log')).toHaveCount(0)

  warn('[WARN] skipped something')
  await page.goto(`${service.url}/runs/${await backUp(page, service, 1)}`)
  await expect(main(page).getByText('WARN skipped something')).toBeVisible()
  await expect(button(page, 'Download the list')).toHaveCount(0)
})

test('a plan with a missing folder shows how to mount it', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  rmSync(join(service.source, 'photos'), { recursive: true })
  await backUp(page, service, 1)
  await page.goto(service.url + '/plans/1')
  await button(page, 'Show how to mount a folder').click()
  await expect(page.getByText(':/source/photos:ro')).toBeVisible()
  await expect(button(page, 'Show how to mount a folder')).toHaveAttribute('aria-expanded', 'true')
  service.mount('photos')
  await page.reload()
  await expect(page.getByRole('alert')).toContainText('a folder is missing')
  await expect(button(page, 'Show how to mount a folder')).toHaveCount(0)
})

test('old data shows its date and a refresh button', async ({ page, service }) => {
  service.mount('photos')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  for (const path of ['/plans', '/plans/1', '/runs/1']) {
    await page.goto(service.url + path)
    if (path === '/runs/1') await expect(heading(page)).toHaveText('Photos')
    else await expect(main(page).getByText('Photos').first()).toBeVisible()
    await page.route(/api\/(plans|runs\/1)$/, (route) => route.abort())
    await backUp(page, service, 1) // a live update makes the page read again
    await expect(page.getByRole('alert').filter({ hasText: /Showing what was read \w+/ })).toBeVisible({
      timeout: 15_000,
    })
    await expect(main(page).getByText('Photos').first()).toBeVisible()
    await page.unroute(/api\/(plans|runs\/1)$/)
    await button(page, 'Refresh').click()
    await expect(button(page, 'Refresh')).toHaveCount(0)
  }
})

for (const [size, viewport] of Object.entries({
  desktop: { width: 1280, height: 900 },
  phone: { width: 390, height: 844 },
})) {
  for (const colorScheme of ['dark', 'light'] as const) {
    test(`plan and run pages are accessible, ${size} ${colorScheme}`, async ({ page, service }) => {
      test.slow()
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      service.mount('appdata', 'photos', 'documents', 'photos/private')
      await service.setUp(page)
      const check = async (path: string, name: string, shown: string) => {
        if (path) await page.goto(service.url + path)
        await expect(main(page).getByText(shown).first()).toBeVisible()
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
      }
      await check('/plans', 'plans-empty', 'No plans yet')
      await check('/plans/new', 'form-empty', 'Nothing is preselected')
      await page.getByLabel('Plan name').fill('Appdata')
      await folder(page, 'appdata').check()
      await page.locator('label', { hasText: 'Deep Archive' }).click()
      await button(page, 'Folder not listed? Show how to mount it').click()
      await check('', 'form-filled', 'Mount it read-only')
      await page.getByLabel('Repeats').selectOption('Weekly')
      truncateSync(join(service.source, 'appdata/file'), 1.84e12)
      await folder(page, 'photos').check()
      await check('', 'form-large', 'The first upload is large')
      truncateSync(join(service.source, 'appdata/file'), 10)
      await page.getByLabel('Exclusions').fill('[abc')
      await button(page, 'Create plan').click()
      await check('', 'form-refused', 'Line 1 is not a valid pattern')

      await createPlan(page, service, 'Appdata', ['appdata'], ['**/cache', '*.tmp'])
      await createPlan(page, service, 'Photos', ['photos'])
      await createPlan(page, service, 'Documents', ['documents'])
      await check('/plans/1', 'plan-never-run', 'No backup has run yet')
      await check('/plans/1/edit', 'form-edit', 'No changes yet.')
      await check('/plans/new', 'form-all-used', 'Already in plan Photos')
      await backUp(page, service, 1)
      chmodSync(join(service.source, 'photos/private/file'), 0)
      const warned = await backUp(page, service, 2)
      rmSync(join(service.source, 'documents'), { recursive: true })
      const failed = await backUp(page, service, 3)
      await check('/plans', 'plans', 'Succeeded with warnings')
      await check('/plans/1', 'plan', 'Recent runs')
      await check('/plans/3', 'plan-failed', 'a folder is missing')
      await check('/runs/1', 'run-succeeded', 'Added to repository')
      await check(`/runs/${warned}`, 'run-warnings', 'Permission denied')
      await check(`/runs/${failed}`, 'run-failed', 'a folder is missing')

      const release = holdBackups(service)
      await page.request.post(service.url + '/api/plans/1/runs')
      await page.request.post(service.url + '/api/plans/2/runs')
      await page.request.put(service.url + '/api/plans/3', { data: { enabled: false } })
      await check('/plans', 'plans-running', 'Already running.')
      await check('/plans/2', 'plan-queued', 'Already queued behind the Appdata backup')
      await check('/plans/3', 'plan-disabled', 'This plan is disabled')
      await check('/plans/1', 'plan-running', 'See the run')
      await check('/runs/4', 'run-running', 'Backing up')
      await service.stop()
      await service.start()
      await service.signIn(page)
      await check('/runs/4', 'run-interrupted', 'Rusticle stopped during this backup')
      release()
      await check('', 'run-caught-up', 'Rusticle caught up')

      service.rustic(`[ -z "$backup" ] || { echo 'error: it broke' >&2; exit 1; }; real "$@"`)
      await backUp(page, service, 1)
      const retry = await backUp(page, service, 1)
      await check('/plans', 'plans-retry', 'Rusticle tries again')
      await check('/plans/1', 'plan-retry', 'retry 2 of 3')
      await check(`/runs/${retry}`, 'run-retry', 'Retry 1 of 3')
    })

    test(`a stalled run is accessible, ${size} ${colorScheme}`, async ({ page, service }) => {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      service.mount('appdata')
      await service.setUp(page)
      await createPlan(page, service, 'Appdata', ['appdata'])
      holdBackups(service)
      await page.request.post(service.url + '/api/plans/1/runs')
      await stall(page)
      for (const [path, name, shown] of [
        ['/plans', 'plans-stalled', 'has made no progress since'],
        ['/plans/1', 'plan-stalled', 'See the run'],
        ['/runs/1', 'run-stalled', 'No progress for 1 h 5 min'],
      ]) {
        await page.goto(service.url + path)
        await expect(main(page).getByText(shown).first()).toBeVisible()
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
      }
      await page.unrouteAll({ behavior: 'ignoreErrors' }) // the service stops first
    })
  }
}
