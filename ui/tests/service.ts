import { test as base, expect, type Page } from '@playwright/test'
import { spawn, type ChildProcess } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { keyId, secretKey, settingsBlock, StandInAWS } from './aws'

export const password = 'correct horse battery'

/** A real service with its own database and port. */
export class Service {
  readonly config = mkdtempSync(join(tmpdir(), 'rusticle-'))
  readonly aws = new StandInAWS()
  url = ''
  /** From the log. Only there while setup is unfinished. */
  code = ''
  private process?: ChildProcess
  private awsUrl?: string

  async start() {
    this.awsUrl ??= await this.aws.start()
    // A restart keeps the port, so an open page finds it again.
    const listen = this.url ? new URL(this.url).host : '127.0.0.1:0'
    const process = (this.process = spawn('../bin/rusticle', [
      '-listen',
      listen,
      '-config',
      this.config,
      '-rustic',
      '../bin/rustic',
      '-aws-endpoint',
      this.awsUrl,
    ]))
    this.url = await new Promise((resolve, reject) => {
      let log = ''
      process.stderr!.on('data', (data) => {
        log += data
        const address = log.match(/listening on (\S+)/)
        if (!address) return
        this.code = log.match(/one-time code: (\S+)/)?.[1] ?? ''
        resolve(`http://${address[1]}`)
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
  },
})
