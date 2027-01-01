import { test as base, expect, type Page } from '@playwright/test'
import { spawn, type ChildProcess } from 'node:child_process'
import { chmodSync, mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { env } from 'node:process'
import { DatabaseSync } from 'node:sqlite'
import { keyId, secretKey, settingsBlock, StandInAWS } from './aws'

export const password = 'correct horse battery'

/** A real service with its own database and port. */
export class Service {
  readonly config = mkdtempSync(join(tmpdir(), 'rusticle-'))
  /** Where the user's folders are mounted. Next to it, local folders stand in for the buckets. */
  readonly source = join(realpathSync(mkdtempSync(join(tmpdir(), 'rusticle-source-'))), 'source')
  readonly aws = new StandInAWS()
  url = ''
  /** The container's time zone, from the next start. */
  zone = 'UTC'
  /** From the log. Only there while setup is unfinished. */
  code = ''
  private process?: ChildProcess
  private awsUrl?: string

  /** Puts a file in each folder under /source. */
  mount(...folders: string[]) {
    for (const folder of folders) {
      mkdirSync(join(this.source, folder), { recursive: true })
      writeFileSync(join(this.source, folder, 'file'), folder)
    }
  }

  /** Replaces rustic. The script can run the real one with: real "$@". $backup is only set for a backup. */
  rustic(script: string) {
    const dir = resolve(this.source, '..')
    writeFileSync(
      join(dir, 'rustic'),
      `#!/bin/sh
export RUSTIC_REPOSITORY='${dir}/cold' RUSTIC_REPO_HOT='${dir}/hot'
real() { '${resolve('../bin/rustic')}' "$@"; }
case "$*" in *" backup "*) backup=1;; *) backup=;; esac
${script}
`,
    )
    chmodSync(join(dir, 'rustic'), 0o700)
  }

  async start() {
    if (!this.awsUrl) this.rustic('real "$@"')
    this.awsUrl ??= await this.aws.start()
    // A restart keeps the port, so an open page finds it again.
    const listen = this.url ? new URL(this.url).host : '127.0.0.1:0'
    const process = (this.process = spawn(
      '../bin/rusticle',
      [
        '-listen',
        listen,
        '-config',
        this.config,
        '-rustic',
        join(this.source, '../rustic'),
        '-source',
        this.source,
        '-aws-endpoint',
        this.awsUrl,
      ],
      { env: { ...env, TZ: this.zone } },
    ))
    this.url = await new Promise((done, reject) => {
      let log = ''
      process.stderr!.on('data', (data) => {
        log += data
        const address = log.match(/listening on (\S+)/)
        if (!address) return
        this.code = log.match(/one-time code: (\S+)/)?.[1] ?? ''
        done(`http://${address[1]}`)
      })
      process.on('exit', () => reject(new Error(`the service stopped: ${log}`)))
    })
  }

  /** Sets the admin password and signs this page's browser in. */
  async claim(page: Page) {
    const res = await page.request.post(this.url + '/api/setup', { data: { code: this.code, password } })
    expect(res.status()).toBe(204)
  }

  /** Finishes setup and signs this page's browser in, for tests about something else. */
  async setUp(page: Page) {
    await this.claim(page)
    const res = await page.request.post(this.url + '/api/connection', { data: { settingsBlock, keyId, secretKey } })
    expect(await res.text()).toContain('"passed":true')
    await this.confirmKit(page)
  }

  /** Finishes setup, as another tab would. */
  async confirmKit(page: Page) {
    const kit = (await page.request.post(this.url + '/api/recovery-kit', { data: {} })).headers()['rusticle-kit']
    const res = await page.request.post(this.url + '/api/recovery-kit/confirmation', { data: { kit } })
    expect(res.status()).toBe(204)
  }

  /** Signs this page's browser in again, after a restart. */
  async signIn(page: Page) {
    expect((await page.request.post(this.url + '/api/session', { data: { password } })).status()).toBe(204)
  }

  /** Moves everything about these plans into the past, as if nothing had happened since. The service must be stopped. */
  age(days: number, ...plans: number[]) {
    const db = new DatabaseSync(join(this.config, 'rusticle.db'))
    for (const plan of plans) {
      const by = days * 86_400
      db.prepare('UPDATE plans SET saved_at = saved_at - ?, scheduled_at = scheduled_at - ? WHERE id = ?').run(
        by,
        by,
        plan,
      )
      db.prepare(
        'UPDATE runs SET queued_at = queued_at - ?, started_at = started_at - ?, ended_at = ended_at - ? WHERE plan = ?',
      ).run(by, by, by, plan)
    }
    db.close()
  }

  /** Makes a plan that waits look as if its schedule had queued it, this many minutes ago. */
  due(plan: number, minutes: number) {
    const db = new DatabaseSync(join(this.config, 'rusticle.db'), { timeout: 5_000 }) // the service uses it too
    db.prepare('UPDATE queue SET due_at = ? WHERE plan = ?').run(Math.floor(Date.now() / 1000) - minutes * 60, plan)
    db.close()
  }

  /** Stops answering without closing connections, like a NAS that hangs. */
  pause(paused: boolean) {
    this.process!.kill(paused ? 'SIGSTOP' : 'SIGCONT')
  }

  /** Tests end with SIGKILL, because a clean stop waits for the browser's spare connections. */
  async stop(signal: NodeJS.Signals = 'SIGTERM') {
    if (!this.process || this.process.exitCode !== null || this.process.signalCode) return
    const exited = new Promise((resolve) => this.process!.on('exit', resolve))
    this.process.kill(signal)
    await exited
  }
}

export const test = base.extend<{ service: Service }>({
  // oxlint-disable-next-line no-empty-pattern -- Playwright requires a destructured first argument
  service: async ({}, use) => {
    const service = new Service()
    await service.start()
    // oxlint-disable-next-line react/rules-of-hooks -- Playwright's use, not React's
    await use(service)
    await service.stop('SIGKILL')
    service.aws.stop()
    rmSync(service.config, { recursive: true })
    rmSync(join(service.source, '..'), { recursive: true })
  },
})
