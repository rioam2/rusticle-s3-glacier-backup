import { expect, type Page } from '@playwright/test'
import { renameSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { expectAccessible } from './accessible'
import { test, type Service } from './service'

const main = (page: Page) => page.getByRole('main')
const heading = (page: Page) => page.getByRole('heading', { level: 1 })
const button = (page: Page, name: string) => main(page).getByRole('button', { name, exact: true })
const link = (page: Page, name: string) => main(page).getByRole('link', { name, exact: true })
const entry = (page: Page, plan: string) =>
  main(page)
    .getByRole('article')
    .filter({ has: page.getByRole('heading', { name: plan }) })
const aside = (page: Page) => page.getByRole('complementary', { name: 'Protection' })

/** Creates a nightly plan for each folder. The time is always half a day away, so that no test gets to it. */
async function plans(page: Page, service: Service, ...names: string[]) {
  service.mount(...names)
  const time = `${String((new Date().getUTCHours() + 12) % 24).padStart(2, '0')}:00`
  for (const name of names) {
    const res = await page.request.post(service.url + '/api/plans', {
      data: {
        name,
        folders: [join(service.source, name)],
        exclusions: [],
        storageClass: 'DEEP_ARCHIVE',
        schedule: { day: null, time },
      },
    })
    expect(res.status(), await res.text()).toBe(201)
  }
}

async function start(page: Page, service: Service, plan: number) {
  return (await (await page.request.post(`${service.url}/api/plans/${plan}/runs`)).json()).id as number
}
async function backUp(page: Page, service: Service, plan: number) {
  const id = await start(page, service, plan)
  await expect
    .poll(async () => (await (await page.request.get(`${service.url}/api/runs/${id}`)).json()).result)
    .not.toBe('running')
}

/** Makes some plans late, with a last run that failed. */
async function late(page: Page, service: Service, days: number, ...late: [plan: number, folder: string][]) {
  for (const [plan, folder] of late) {
    renameSync(join(service.source, folder), join(service.source, '..', folder))
    await backUp(page, service, plan)
  }
  await service.stop()
  service.age(days, ...late.map(([plan]) => plan))
  // Otherwise the backups that were missed start at once, and wait for each other.
  service.rustic('[ $backup ] && exit 1; real "$@"')
  await service.start()
  await service.signIn(page)
}

/** Waits for the first settings copy, which follows setup. */
const saved = (service: Service) => expect.poll(() => service.aws.settingsCopy.length).toBeGreaterThan(0)

const hold = (service: Service) => {
  service.mount('../hold')
  service.rustic(`while [ $backup ] && [ -e "$(dirname "$0")/hold" ]; do sleep 0.05; done; real "$@"`)
  return () => rmSync(join(service.source, '../hold'), { recursive: true })
}

type State = { name: string; make: (page: Page, service: Service) => Promise<void>; see: (page: Page) => Promise<void> }
const states: State[] = [
  {
    name: 'no plans',
    make: async () => {},
    see: async (page) => {
      await expect(heading(page)).toHaveText('Nothing is backed up yet')
      await expect(link(page, 'Create a plan')).toBeVisible()
    },
  },
  {
    name: 'everything is fine',
    make: async (page, service) => {
      await plans(page, service, 'Appdata', 'Photos')
      await backUp(page, service, 1)
      await backUp(page, service, 2)
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('Everything is backed up.')
      await expect(main(page)).toContainText('Appdata and Photos are on time.')
      await expect(entry(page, 'Appdata')).toContainText('Healthy')
      await expect(entry(page, 'Appdata')).toContainText(
        /Last run .*Last backup succeeded .* added\. Next backup .*, in 1[12] h/s,
      )
      await expect(aside(page)).toContainText('Missed-backup alarm on AWSOn')
      await expect(aside(page)).toContainText('Fires after 2 days')
      await expect(aside(page)).toContainText('Data current')
      await expect(aside(page)).toContainText(/Settings copyUp to dateLast saved /)
      await expect(page.getByRole('button', { name: 'Nothing needs attention' })).toBeVisible()
      // Parts of the boards that are not built yet.
      await expect(main(page)).not.toContainText(/Restore|Snapshots|Stored by|Billed|Estimated/)
    },
  },
  {
    name: 'one late plan beside a healthy one',
    make: async (page, service) => {
      await plans(page, service, 'Appdata', 'Photos')
      await backUp(page, service, 1)
      await backUp(page, service, 2)
      await late(page, service, 13, [2, 'Photos'])
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('Photos has not been backed up for 13 days.')
      await expect(main(page)).toContainText('Your stored backups are not affected. Appdata is on time.')
      await expect(link(page, 'Open the Photos plan')).toHaveAttribute('href', '/plans/2')
      await expect(entry(page, 'Photos')).toContainText('Late · 13 days')
      await expect(entry(page, 'Photos')).toContainText('The last good backup ended')
      await expect(entry(page, 'Appdata')).toContainText('Healthy')
      const bell = page.getByRole('button', { name: 'Needs attention: 1 item' })
      await bell.click()
      await expect(page.getByRole('dialog')).toContainText('Photos is late')
      await expect(page.getByRole('dialog').getByRole('link', { name: 'Open plan' })).toHaveAttribute(
        'href',
        '/plans/2',
      )
      await page.keyboard.press('Escape')
    },
  },
  {
    name: 'several problems',
    make: async (page, service) => {
      await plans(page, service, 'Appdata', 'Photos', 'Documents')
      for (const plan of [1, 2, 3]) await backUp(page, service, plan)
      renameSync(join(service.source, 'Documents'), join(service.source, '../Documents'))
      await backUp(page, service, 3)
      await late(page, service, 5, [2, 'Photos'])
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('2 of 3 plans need attention.')
      await expect(main(page)).toContainText(
        'Photos (late) and Documents (failed). Your stored backups are not affected.',
      )
      await expect(entry(page, 'Documents')).toContainText('Failed')
    },
  },
  {
    name: 'warnings',
    make: async (page, service) => {
      await plans(page, service, 'Appdata', 'Photos')
      await backUp(page, service, 2)
      service.rustic(
        `real "$@"; [ $backup ] && { echo '{"message_type":"error","error":{"message":"Error: Permission denied"},"during":"archival","item":"/source/Appdata/x"}' >&2; exit 3; }; exit 0`,
      )
      await backUp(page, service, 1)
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('Backed up, with warnings.')
      await expect(main(page)).toContainText('Appdata finished with warnings. Photos is on time.')
      await expect(entry(page, 'Appdata')).toContainText('On time, with warnings')
      await expect(entry(page, 'Appdata').getByRole('link', { name: 'See the run' })).toHaveAttribute('href', '/runs/2')
    },
  },
  {
    name: 'a first backup that runs, and one that waits',
    make: async (page, service) => {
      await plans(page, service, 'Appdata', 'Photos')
      await backUp(page, service, 1)
      hold(service)
      await start(page, service, 2)
      await start(page, service, 1)
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('Not everything is backed up yet.')
      await expect(main(page)).toContainText('Photos has no backup yet. Appdata is on time.')
      await expect(entry(page, 'Photos')).toContainText('No backup yet')
      await expect(entry(page, 'Photos')).toContainText('Not protected until the first backup finishes.')
      await expect(entry(page, 'Appdata')).toContainText('Waiting for Photos backup')
      await expect(entry(page, 'Appdata')).toContainText('Queued')
    },
  },
  {
    name: 'a disabled plan',
    make: async (page, service) => {
      await plans(page, service, 'Appdata', 'Photos')
      await backUp(page, service, 1)
      await backUp(page, service, 2)
      await page.request.put(service.url + '/api/plans/2', { data: { enabled: false } })
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('Every enabled plan is backed up.')
      await expect(main(page)).toContainText('Photos is disabled and not protecting new changes. Appdata is on time.')
      await expect(entry(page, 'Photos')).toContainText('No new backups and no late alert until you enable it.')
      await expect(main(page)).not.toContainText(/paused/i)
      await expect(button(page, 'Enable plan')).toBeVisible()
    },
  },
  {
    name: 'an alarm that is off',
    make: async (page, service) => {
      service.aws.alarmOn = false
      service.aws.confirmed = 0
      await page.request.post(service.url + '/api/connection/refresh')
      await plans(page, service, 'Appdata')
      await backUp(page, service, 1)
    },
    see: async (page) => {
      await expect(heading(page)).toHaveText('Backed up, but 2 things need attention.')
      await expect(main(page)).toContainText('The missed-backup alarm is off')
      await expect(main(page)).toContainText('missed_backup_alarm_enabled = true')
      await expect(aside(page)).toContainText('Not confirmed')
      await expect(page.getByRole('button', { name: 'Needs attention: 2 items' })).toBeVisible()
    },
  },
  {
    name: 'a settings copy that is behind',
    make: async (page, service) => {
      await saved(service)
      service.aws.waiting = true
      await plans(page, service, 'Appdata')
    },
    see: async (page) => {
      await expect(aside(page)).toContainText(
        /Settings copyBehindLast saved .* Your latest changes are not in it yet\./,
      )
      await expect(page.getByRole('button', { name: 'Nothing needs attention' })).toBeVisible()
    },
  },
  {
    name: 'a settings copy that could not be saved',
    make: async (page, service) => {
      await saved(service)
      service.aws.refusesCopy = true
      await plans(page, service, 'Appdata')
      await backUp(page, service, 1)
    },
    see: async (page) => {
      await expect(aside(page)).toContainText(/Settings copyNot savedLast saved .* Your latest changes are not in it\./)
      await expect(heading(page)).toHaveText('Backed up, but 1 thing needs attention.')
      // What happened, whether stored data is safe, and what to do next.
      await expect(main(page)).toContainText(
        /The settings copy is not saved.*AWS does not let this key use example-settings\. Your stored backups are not affected\..*Test the connection to AWS in Settings\./,
      )
      await expect(page.getByRole('button', { name: 'Needs attention: 1 item' })).toBeVisible()
    },
  },
  {
    name: 'a settings copy that something else changed',
    make: async (page, service) => {
      await saved(service)
      service.aws.settingsCopy = Buffer.from('something else')
      await plans(page, service, 'Appdata')
      await backUp(page, service, 1)
    },
    see: async (page) => {
      await expect(aside(page)).toContainText('Settings copyNot saved')
      await expect(main(page)).toContainText(
        /The copy on AWS can't be used.*Rusticle doesn't overwrite it\. Your stored backups are not affected\..*Check whether another install/,
      )
    },
  },
  {
    name: 'values from AWS that could not be read',
    make: async (page, service) => {
      await plans(page, service, 'Appdata')
      await backUp(page, service, 1)
      service.aws.refusesAlarms = true
      await page.request.post(service.url + '/api/connection/refresh')
    },
    see: async (page) => {
      await expect(main(page)).toContainText('The values from AWS could not be read')
      await expect(main(page)).toContainText(/Showing the last values, from .*Backups are not affected/)
      await expect(aside(page)).toContainText('Stale · from')
      await expect(aside(page)).toContainText('AWSOn')
    },
  },
]

for (const { name, make, see } of states)
  for (const [size, viewport] of Object.entries({
    desktop: { width: 1280, height: 900 },
    phone: { width: 390, height: 844 },
  }))
    test(`${name}, on ${size}`, async ({ page, service }) => {
      await page.setViewportSize(viewport)
      await page.emulateMedia({ colorScheme: size === 'desktop' ? 'dark' : 'light', reducedMotion: 'reduce' })
      await service.setUp(page)
      await make(page, service)
      await page.goto(service.url)
      await see(page)
      await expectAccessible(page)
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    })

test('no verdict is shown until it is known', async ({ page, service }) => {
  await service.setUp(page)
  await plans(page, service, 'Appdata')
  await backUp(page, service, 1)
  let answer = () => {}
  const held = new Promise<void>((resolve) => (answer = resolve))
  await page.route('**/api/plans', async (route) => {
    await held
    await route.continue()
  })
  await page.goto(service.url)
  await expect(main(page)).toContainText('No verdict is shown until it is known.')
  await expect(heading(page)).toHaveText('Overview')
  answer()
  await expect(heading(page)).toHaveText('Everything is backed up.')
  await page.route('**/api/plans', (route) => route.fulfill({ status: 500 }))
  await page.request.put(service.url + '/api/plans/1', { data: { enabled: false } })
  await page.reload()
  await expect(main(page)).toContainText('Could not load plans')
  await expect(heading(page)).toHaveText('Overview')
})

test('opening the page asks AWS nothing, and the button does', async ({ page, service }) => {
  await service.setUp(page)
  await plans(page, service, 'Appdata')
  await backUp(page, service, 1)
  const asked = service.aws.asked
  await page.goto(service.url)
  await expect(aside(page)).toContainText('AWSOn')
  await page.reload()
  await expect(aside(page)).toContainText('AWSOn')
  expect(service.aws.asked).toBe(asked)

  service.aws.alarmOn = false
  await button(page, 'Refresh from AWS').click()
  await expect(aside(page)).toContainText('AWSOff')
  const live = { timeout: 10_000 } // updates come every 5 seconds
  await expect(heading(page)).toHaveText('Backed up, but 1 thing needs attention.', live)
  service.aws.alarmOn = true
  await button(page, 'Refresh from AWS').click()
  await expect(heading(page)).toHaveText('Everything is backed up.', live)
  service.aws.refusesAlarms = true
  await button(page, 'Refresh from AWS').click()
  await expect(aside(page)).toContainText('Stale')
  service.aws.refusesAlarms = false
  await button(page, 'Try again').click()
  await expect(aside(page)).toContainText('Data current')
})

test('a late plan says so on its own page and in the list', async ({ page, service }) => {
  await service.setUp(page)
  await plans(page, service, 'Photos')
  await backUp(page, service, 1)
  await late(page, service, 3, [1, 'Photos'])
  for (const path of ['/plans', '/plans/1']) {
    await page.goto(service.url + path)
    await expect(main(page)).toContainText('Late · 3 days')
  }
})
