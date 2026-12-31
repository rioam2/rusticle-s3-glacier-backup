import { expect, type Page } from '@playwright/test'
import { readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { test, type Service } from './service'

const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const link = (page: Page, name: string) => page.getByRole('link', { name, exact: true })
const heading = (page: Page) => page.getByRole('heading', { level: 1 })
const main = (page: Page) => page.getByRole('main')
const cell = (page: Page, text: string) => page.getByRole('row').filter({ hasText: text })

async function createPlans(page: Page, service: Service, ...names: string[]) {
  for (const name of names) {
    service.mount(name.toLowerCase())
    const data = {
      name,
      folders: [join(service.source, name.toLowerCase())],
      exclusions: [],
      storageClass: 'DEEP_ARCHIVE',
    }
    expect((await page.request.post(service.url + '/api/plans', { data })).status()).toBe(201)
  }
}

const start = (page: Page, service: Service, plan: number) => page.request.post(`${service.url}/api/plans/${plan}/runs`)

async function backUp(page: Page, service: Service, plan: number) {
  const { id } = await (await start(page, service, plan)).json()
  await expect
    .poll(async () => (await (await page.request.get(`${service.url}/api/runs/${id}`)).json()).result)
    .not.toBe('running')
}

/** rustic says how far it is, then waits until the file is gone. */
function progress(service: Service, ...lines: object[]) {
  const dir = join(service.source, '..')
  writeFileSync(join(dir, 'said'), lines.map((l) => JSON.stringify({ message_type: 'status', ...l }) + '\n').join(''))
  writeFileSync(join(dir, 'hold'), '')
  service.rustic(`if [ $backup ]; then
    echo '[INFO] starting to backup ["x"] ...' >&2
    cat "$(dirname "$0")/said"
    while [ -e "$(dirname "$0")/hold" ]; do sleep 0.05; done
  fi
  real "$@"`)
  return () => rmSync(join(dir, 'hold'))
}
const gb = 1e9
const steady = [
  { seconds_elapsed: 0, bytes_done: 0, total_bytes: 100 * gb },
  { seconds_elapsed: 300, bytes_done: 10 * gb, total_bytes: 100 * gb, seconds_remaining: 2700 },
  { seconds_elapsed: 600, bytes_done: 20 * gb, total_bytes: 100 * gb, seconds_remaining: 2400 },
  { seconds_elapsed: 1260, bytes_done: 42 * gb, total_bytes: 100 * gb, seconds_remaining: 1740 },
]

test('a running backup shows its step, percentage, time left and log, and can be cancelled', async ({
  page,
  service,
}) => {
  await service.setUp(page)
  await createPlans(page, service, 'Appdata')
  progress(service, ...steady)
  await start(page, service, 1)
  await page.goto(service.url + '/runs/1')
  const bar = page.getByRole('main').getByRole('progressbar', { name: 'Backing up' })
  await expect(bar).toHaveAttribute('aria-valuenow', '42')
  await expect(page.getByRole('list', { name: 'Backup steps' }).locator('[aria-current=step]')).toHaveText('Uploading')
  await expect(main(page).getByText(/^About 29 min left\./)).toBeVisible()
  await expect(main(page).getByText('42 GB of 100 GB')).toBeVisible()
  await expect(button(page, 'Backup · Appdata · running 42%')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Run log' })).toContainText('The backup of Appdata started')

  await button(page, 'Cancel run').click()
  const dialog = page.getByRole('dialog', { name: 'Cancel this backup?' })
  await expect(dialog).toContainText('They are not affected.')
  await expect(dialog.getByRole('button', { name: 'Keep waiting' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(button(page, 'Cancel run')).toBeFocused()
  await button(page, 'Cancel run').click()
  await dialog.getByRole('button', { name: 'Cancel run' }).click()
  await expect(main(page).getByText('Cancelled', { exact: true }).first()).toBeVisible({ timeout: 10_000 })
  const notice = main(page).getByRole('status').filter({ hasText: 'You cancelled this backup' })
  await expect(notice).toContainText('Your stored backups are not affected.')
  await expect(page.getByRole('region', { name: 'Run log' })).toContainText('You cancelled it')
  await expect(button(page, 'Cancel run')).toHaveCount(0)
  await expect(button(page, 'Run plan now')).toBeEnabled()
  await page.goto(service.url + '/plans')
  await expect(main(page).getByText(/^You cancelled the backup /)).toBeVisible()
})

test('nothing is claimed while the total or the speed is unknown', async ({ page, service }) => {
  await service.setUp(page)
  await createPlans(page, service, 'Appdata')
  const release = progress(service, { seconds_elapsed: 60, bytes_done: 3 * gb })
  await start(page, service, 1)
  await page.goto(service.url + '/runs/1')
  await expect(main(page).getByText('The total is not known until the scan ends')).toBeVisible()
  await expect(main(page).getByText('3 GB so far')).toBeVisible()
  await expect(main(page).getByRole('progressbar')).not.toHaveAttribute('aria-valuenow')
  await expect(main(page).getByText(/ left/)).toHaveCount(0)
  release()
  await expect(main(page).getByText('Succeeded', { exact: true })).toBeVisible({ timeout: 10_000 })
  await expect(page.getByRole('list', { name: 'Backup steps' }).getByRole('listitem')).toHaveText(
    ['Starting', 'Scanning files', 'Uploading', 'Writing snapshot', 'Finished'].map((s) => `${s}, done`),
  )
})

test('a queued backup can be cancelled, and starts no more', async ({ page, service }) => {
  await service.setUp(page)
  await createPlans(page, service, 'Appdata', 'Photos')
  const release = progress(service, ...steady)
  await start(page, service, 1)
  await start(page, service, 2)
  await page.goto(service.url + '/runs')
  await expect(cell(page, 'Queued')).toContainText('Waiting for the Appdata backup')
  await cell(page, 'Queued').click()
  await expect(heading(page)).toHaveText('Photos')
  const waiting = main(page).getByRole('status').filter({ hasText: 'Backups run one at a time' })
  await expect(waiting).toContainText('when the Appdata backup ends. About 29 min left.')
  await waiting.getByRole('button', { name: 'Cancel run' }).click()
  await expect(main(page).getByText('You cancelled this backup before it started')).toBeVisible()
  await expect(button(page, 'Run now')).toBeEnabled()
  release()
  await page.goto(service.url + '/runs')
  await expect(cell(page, 'Cancelled')).toHaveCount(1)
  await expect(cell(page, 'Succeeded')).toHaveCount(1, { timeout: 10_000 })
  await expect(page.getByRole('row')).toHaveCount(3)
})

test('a cancel that comes too late says so', async ({ page, service }) => {
  await service.setUp(page)
  await createPlans(page, service, 'Appdata')
  progress(service, ...steady)
  await start(page, service, 1)
  await page.route('**/api/runs/1/cancel', (route) =>
    route.fulfill({ status: 409, json: { error: 'the run has already ended' } }),
  )
  await page.goto(service.url + '/runs/1')
  await button(page, 'Cancel run').click()
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel run' }).click()
  await expect(main(page).getByText('The run has already ended.')).toBeVisible()
  await page.unroute('**/api/runs/1/cancel')
  await page.route('**/api/runs/1/cancel', (route) => route.abort())
  await button(page, 'Cancel run').click()
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel run' }).click()
  await expect(page.getByRole('alert')).toBeVisible()
})

test('the history is filtered and paged, and says when it can not be read', async ({ page, service }) => {
  await service.setUp(page)
  await page.goto(service.url)
  await link(page, 'Runs').first().click()
  await expect(page.getByRole('heading', { name: 'No runs yet' })).toBeVisible()
  await expect(link(page, 'Create a plan')).toBeVisible()
  await createPlans(page, service, 'Appdata', 'Photos')
  service.rustic(`[ -z "$backup" ] || { echo 'error: it broke' >&2; exit 1; }; real "$@"`)
  for (let n = 0; n < 27; n++) await backUp(page, service, 1)
  service.rustic('real "$@"')
  await backUp(page, service, 2)
  await page.reload()
  await expect(main(page).getByText('Showing 25 of 28')).toBeVisible()
  await expect(cell(page, 'Photos')).toContainText('Succeeded')
  await button(page, 'Show 3 more').click()
  await expect(main(page).getByText('Showing 28 of 28')).toBeVisible()
  await expect(button(page, /more/.source)).toHaveCount(0)
  await page.getByLabel('Plan').selectOption('Photos')
  await expect(main(page).getByText('Showing 1 of 1')).toBeVisible()
  await page.getByLabel('Result').selectOption('Failed')
  await expect(page.getByRole('heading', { name: 'No runs match these filters' })).toBeVisible()
  await button(page, 'Clear filters').click()
  await expect(main(page).getByText('Showing 25 of 28')).toBeVisible()
  let failed = 0
  await page.route('**/api/runs?*', (route) => {
    failed++
    return route.abort()
  })
  await page.reload()
  await expect(page.getByRole('alert')).toContainText('Could not load runs')
  await expect.poll(() => failed).toBe(2) // the first live update makes the page read again
  await page.unroute('**/api/runs?*')
  await button(page, 'Try again').click()
  await expect(main(page).getByText('Showing 25 of 28')).toBeVisible()
})

test('a log shows its end, and all of it can be downloaded', async ({ page, service }) => {
  await service.setUp(page)
  await createPlans(page, service, 'Appdata')
  service.rustic(
    `if [ $backup ]; then n=0; while [ $n -lt 250 ]; do n=$((n+1)); echo "[WARN] line $n." >&2; done; fi; real "$@"`,
  )
  await backUp(page, service, 1)
  await page.goto(service.url + '/runs/1')
  await expect(main(page).getByText('Showing the last 200 lines.')).toBeVisible()
  const log = page.getByRole('region', { name: 'Run log' })
  await expect(log).toContainText('WARN line 250.')
  expect(await log.evaluate((e) => e.scrollHeight - e.scrollTop - e.clientHeight)).toBeLessThan(2)
  await expect(log.getByText('WARN line 7.')).toHaveCount(0)
  const started = page.waitForEvent('download')
  await link(page, 'Download full log').click()
  expect(readFileSync(await (await started).path(), 'utf8')).toContain('WARN line 7.\n')

  rmSync(join(service.config, 'logs/1.log'))
  await page.reload()
  await expect(main(page).getByText('There is no log of this run. Logs are kept for 30 days.')).toBeVisible()
})

test('one upload limit is saved in the settings', async ({ page, service }) => {
  await service.setUp(page)
  await createPlans(page, service, 'Appdata', 'Photos')
  progress(service, ...steady)
  await start(page, service, 1)
  await start(page, service, 2)
  await page.goto(service.url + '/settings')
  const section = page.getByRole('region', { name: 'Backups' })
  const save = section.getByRole('button', { name: 'Save' })
  const toggle = section.getByRole('switch', { name: 'Limit upload speed' })
  const speed = section.getByLabel('Speed limit')
  await expect(toggle).not.toBeChecked()
  await expect(save).toHaveAccessibleDescription('No changes to save.')
  await expect(section).not.toContainText(/container.*Docker|socket/i) // a later ticket
  await toggle.check()
  await expect(save).toHaveAccessibleDescription('Fix the speed first.')
  for (const [typed, error] of [
    ['0', 'Enter a speed above 0, or turn the limit off.'],
    ['2.5', 'Enter a whole number.'],
    ['20000', 'Enter at most 10,000, or turn the limit off.'],
  ]) {
    await speed.fill(typed)
    await expect(speed).toHaveAccessibleDescription(new RegExp(`^${error}`))
    await expect(save).toBeDisabled()
  }
  await speed.fill('20')
  await expect(section).toContainText('Unsaved changes in this section.')
  await section.getByRole('button', { name: 'Discard changes' }).click()
  await expect(toggle).not.toBeChecked()
  await toggle.check()
  await speed.fill('20')
  await save.click()
  await expect(section).toContainText(
    'The upload limit is 20 Mbit/s. It applies from the next run. What waits now will use it: Photos. The backup that is running doesn’t change.',
  )
  await page.reload()
  await expect(toggle).toBeChecked()
  await expect(speed).toHaveValue('20')
  await toggle.uncheck()
  await save.click()
  await expect(section).toContainText('Uploads are not limited anymore.')
  await page.route('**/api/upload-limit', (route) =>
    route.request().method() === 'PUT' ? route.abort() : route.continue(),
  )
  await toggle.check()
  await speed.fill('5')
  await save.click()
  await expect(section.getByRole('alert')).toBeVisible()
  await expect(speed).toHaveValue('5')
})

for (const [size, viewport] of Object.entries({
  desktop: { width: 1280, height: 900 },
  phone: { width: 390, height: 844 },
})) {
  for (const colorScheme of ['dark', 'light'] as const) {
    test(`history, live runs and the upload limit are accessible, ${size} ${colorScheme}`, async ({
      page,
      service,
    }) => {
      test.slow()
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.setViewportSize(viewport)
      await service.setUp(page)
      const check = async (path: string, name: string, shown: string) => {
        if (path) await page.goto(service.url + path)
        await expect(main(page).getByText(shown).first()).toBeVisible()
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({ path: join(process.env.SHOTS, `${size}-${colorScheme}-${name}.png`), fullPage: true })
      }
      await check('/runs', 'runs-empty', 'No runs yet')
      await createPlans(page, service, 'Appdata', 'Photos')
      await backUp(page, service, 1)
      service.rustic(`[ -z "$backup" ] || { echo 'error: it broke' >&2; exit 1; }; real "$@"`)
      await backUp(page, service, 2)
      await check('/runs/2', 'run-failed-log', 'it broke')
      progress(service, { seconds_elapsed: 4320, bytes_done: 412 * gb })
      await start(page, service, 1)
      await check('/runs/3', 'run-scanning', '412 GB so far')
      await button(page, 'Cancel run').click()
      await check('', 'cancel-dialog', 'Keep waiting')
      await page.getByRole('dialog').getByRole('button', { name: 'Cancel run' }).click()
      await check('', 'run-cancelled', 'You cancelled this backup')
      progress(service, ...steady)
      await start(page, service, 1)
      await start(page, service, 2)
      await check('/runs/4', 'run-uploading', '42 GB of 100 GB')
      await check('/plans/2', 'plan-queued-cancel', 'Waiting for the Appdata backup')
      await check('/runs', 'runs', 'Queued')
      await page.getByLabel('Result').selectOption('Interrupted')
      await check('', 'runs-filtered-empty', 'No runs match these filters')
      await check(size === 'phone' ? '/settings/backups' : '/settings', 'limit-off', 'A first upload can use all')
      await page.getByRole('switch', { name: 'Limit upload speed' }).check()
      await page.getByLabel('Speed limit').fill('0')
      await check('', 'limit-refused', 'Enter a speed above 0')
      await page.getByLabel('Speed limit').fill('20')
      await check('', 'limit-unsaved', 'Unsaved changes')
      await main(page).getByRole('button', { name: 'Save' }).last().click()
      await check('', 'limit-saved', 'It applies from the next run.')
    })
  }
}
