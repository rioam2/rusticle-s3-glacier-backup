import { expect, type Page } from '@playwright/test'
import { chmodSync, readFileSync, rmSync } from 'node:fs'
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
  await expect(page.getByText(/Healthy|schedule|retention/i)).toHaveCount(0) // later tickets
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

test('only one backup runs at a time, and the page says why', async ({ page, service }) => {
  service.mount('photos', 'documents')
  await service.setUp(page)
  await createPlan(page, service, 'Photos', ['photos'])
  await createPlan(page, service, 'Documents', ['documents'])
  const release = holdBackups(service)
  await page.goto(service.url + '/plans')
  await expect(button(page, 'Run now')).toHaveCount(2)
  // Another tab starts one, before this page hears about it.
  await page.request.post(service.url + '/api/plans/1/runs')
  await button(page, 'Run now').last().click()
  await expect(page.getByText('The Photos backup is running. Backups run one at a time.').first()).toBeVisible()
  await expect(button(page, 'Run now').first()).toBeDisabled()
  release()
  await expect(button(page, 'Run now').first()).toBeEnabled({ timeout: 15_000 })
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
  await expect(main(page).getByText('error: it broke')).toBeVisible()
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
  await expect(main(page).getByText(secret)).toBeVisible()
  await expect(main(page).getByText('Permission denied')).toBeVisible()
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
  await page.goto(service.url + '/plans')
  await expect(page.getByRole('alert')).toContainText('Could not load plans')
  await expect.poll(() => failed).toBe(2) // the first live update makes the page read again
  await page.unroute('**/api/plans')
  await button(page, 'Try again').click()
  await expect(page.getByRole('heading', { name: 'No plans yet' })).toBeVisible()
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
      await check('/plans', 'plans-running', 'Already running.')
      await check('/plans/1', 'plan-running', 'See the run')
      await check('/runs/4', 'run-running', 'Backing up')
      await service.stop()
      release()
      await service.start()
      await page.goto(service.url)
      await page.request.post(service.url + '/api/session', { data: { password: 'correct horse battery' } })
      await check('/runs/4', 'run-interrupted', 'Rusticle stopped during this backup')
    })
  }
}
