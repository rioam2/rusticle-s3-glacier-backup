import { expect, type Page } from '@playwright/test'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { test, type Service } from './service'

/** Puts this many files in a folder that looks like a disk inside /source/photos, or leaves it empty. */
function disk(service: Service, files: number) {
  const folder = join(service.source, 'photos/disk')
  rmSync(folder, { recursive: true, force: true })
  mkdirSync(folder, { recursive: true })
  for (let n = 0; n < files; n++) writeFileSync(join(folder, String(n)), 'x'.repeat(1000))
}

/** Creates a plan and returns what runs it once and opens the run's page. */
async function photos(page: Page, service: Service) {
  await service.setUp(page)
  disk(service, 20)
  const res = await page.request.post(service.url + '/api/plans', {
    data: { name: 'Photos', folders: [join(service.source, 'photos')], storageClass: 'DEEP_ARCHIVE' },
  })
  expect(res.status()).toBe(201)
  return async () => {
    const { id } = await (await page.request.post(service.url + '/api/plans/1/runs')).json()
    await expect
      .poll(async () => (await (await page.request.get(`${service.url}/api/runs/${id}`)).json()).result)
      .not.toBe('running')
    await page.goto(`${service.url}/runs/${id}`)
  }
}

const back = 'Back up anyway'

test('an empty folder fails the backup, and can be let through once', async ({ page, service }) => {
  const run = await photos(page, service)
  await run()
  await expect(page.getByRole('button', { name: back })).toHaveCount(0)
  rmSync(join(service.source, 'photos'), { recursive: true })
  mkdirSync(join(service.source, 'photos'))
  await run()
  await expect(page.getByText('Nothing was backed up: a folder is empty', { exact: true })).toBeVisible()

  // The same on the plan's page.
  await page.goto(service.url + '/plans/1')
  await page.getByRole('button', { name: back }).click()
  const dialog = page.getByRole('dialog', { name: 'Back up although a folder is empty?' })
  await expect(dialog.getByRole('button', { name: 'Don’t back up' })).toBeFocused()
  await page.keyboard.press('Escape')
  await page.goto(service.url + '/runs/2')
  await page.getByRole('button', { name: back }).click()
  await dialog.getByRole('button', { name: back }).click()
  await expect(page).toHaveURL(/runs\/3$/)
  await expect(page.getByRole('main').getByText('Large drop in files')).toBeVisible({ timeout: 15_000 }) // the page updates every 5 seconds
  // Only the plan's latest run offers it.
  await page.goto(service.url + '/runs/2')
  await expect(page.getByRole('button', { name: 'Run plan now' })).toBeVisible()
  await expect(page.getByRole('button', { name: back })).toHaveCount(0)
})

test('a large drop in files is confirmed on the backup that has it', async ({ page, service }) => {
  const run = await photos(page, service)
  await run()
  disk(service, 0)
  await run()
  const confirm = page.getByRole('button', { name: 'Confirm the drop' })
  await expect(page.getByText('has 20 files (20 KB)')).toBeVisible()
  await expect(confirm).toBeVisible()
  await run()

  // The older one has nothing to confirm, and a page that still offers it is refused.
  await page.goto(service.url + '/runs/2')
  await expect(page.getByText('A newer backup was made since')).toBeVisible()
  await expect(confirm).toHaveCount(0)
  await page.goto(service.url + '/plans')
  await expect(page.getByText('Large drop in files. Check that every disk is mounted. See the run.')).toBeVisible()
  await page.goto(service.url + '/plans/1')
  await expect(page.getByRole('main').getByText('Large drop in files')).toBeVisible()
  await page.route('**/api/runs/3/confirm-drop', (route) =>
    route.fulfill({ status: 409, json: { error: 'a newer backup was made in the meantime, so look at that one' } }),
  )
  await confirm.click()
  const dialog = page.getByRole('dialog', { name: 'Confirm that these files are gone?' })
  await expect(dialog.getByRole('button', { name: 'Keep retention stopped' })).toBeFocused()
  await dialog.getByRole('button', { name: 'Confirm the drop' }).click()
  await expect(
    page
      .getByRole('status')
      .filter({ hasText: 'A newer backup was made in the meantime, so look at that one.' })
      .last(),
  ).toBeFocused()
  await page.unroute('**/api/runs/3/confirm-drop')
  await confirm.click()
  await dialog.getByRole('button', { name: 'Confirm the drop' }).click()
  await expect(page.getByText('You confirmed this drop')).toBeVisible()
  await expect(confirm).toHaveCount(0)
  await page.goto(service.url + '/plans')
  await expect(page.getByText('Large drop in files, which you confirmed. See the run.')).toBeVisible()
})

test('a drop stays in sight when a later backup fails', async ({ page, service }) => {
  const run = await photos(page, service)
  await run()
  disk(service, 0)
  await run()
  service.rustic(`if [ $backup ]; then echo 'error: it broke' >&2; exit 1; fi; real "$@"`)
  await run()
  await page.goto(service.url + '/plans/1')
  await expect(page.getByText('The backup failed')).toBeVisible()
  const bell = page.getByRole('button', { name: /^Needs attention/ })
  await bell.click()
  await expect(page.getByText('Photos: a large drop in files')).toBeVisible()
  await bell.click()
  await page.getByRole('link', { name: 'See the backup with the drop' }).click()
  await expect(page).toHaveURL(/runs\/2$/)
  await expect(page.getByRole('button', { name: 'Confirm the drop' })).toBeVisible()
})

for (const [size, viewport] of [
  ['desktop', { width: 1280, height: 900 }],
  ['phone', { width: 390, height: 844 }],
] as const)
  for (const colorScheme of ['dark', 'light'] as const)
    test(`missing files are accessible, ${size} ${colorScheme}`, async ({ page, service }) => {
      test.slow()
      await page.setViewportSize(viewport)
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      const run = await photos(page, service)
      await run()
      const check = async (path: string, name: string, shown: string) => {
        if (path) await page.goto(service.url + path)
        await expect(
          page
            .getByRole(path ? 'main' : 'dialog')
            .getByText(shown)
            .first(),
        ).toBeVisible()
        await expectAccessible(page)
        if (process.env.SHOTS)
          await page.screenshot({
            path: join(process.env.SHOTS, `${size}-${colorScheme}-missing-${name}.png`),
            fullPage: true,
          })
      }
      disk(service, 2)
      await run()
      await run()
      await check('/runs/2', 'drop-older', 'A newer backup was made since')
      await check('/plans', 'drop-list', 'Check that every disk is mounted')
      await check('/plans/1', 'drop-plan', 'Large drop in files')
      await check('/runs/3', 'drop-run', 'Large drop in files')
      await page.getByRole('button', { name: 'Confirm the drop' }).click()
      await check('', 'drop-dialog', 'Confirm that these files are gone?')
      await page.keyboard.press('Escape')
      rmSync(join(service.source, 'photos'), { recursive: true })
      mkdirSync(join(service.source, 'photos'))
      await run()
      await check('/runs/4', 'empty-run', 'a folder is empty')
      await check('/plans/1', 'empty-plan', 'An earlier backup had a large drop in files')
      await page.getByRole('button', { name: back }).click()
      await check('', 'empty-dialog', 'Back up although a folder is empty?')
      expect((await page.request.post(service.url + '/api/runs/3/confirm-drop')).status()).toBe(204)
      await check('/runs/3', 'drop-confirmed', 'You confirmed this drop')
    })
