import { test as base } from '@playwright/test'
import { spawn, type ChildProcess } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

/** A real service with its own database and port. */
export class Service {
  readonly config = mkdtempSync(join(tmpdir(), 'rusticle-'))
  url = ''
  private process?: ChildProcess

  async start() {
    // A restart keeps the port, so an open page finds it again.
    const listen = this.url ? new URL(this.url).host : '127.0.0.1:0'
    const process = this.process = spawn('../bin/rusticle', ['-listen', listen, '-config', this.config, '-rustic', '../bin/rustic'])
    this.url = await new Promise((resolve, reject) => {
      let log = ''
      process.stderr!.on('data', (data) => {
        log += data
        const address = log.match(/listening on (\S+)/)
        if (address) resolve(`http://${address[1]}`)
      })
      process.on('exit', () => reject(new Error(`the service stopped: ${log}`)))
    })
  }

  /** Tests end with SIGKILL, because a clean stop waits for the browser's spare connections. */
  async stop(signal: NodeJS.Signals = 'SIGTERM') {
    if (!this.process || this.process.exitCode !== null) return
    const exited = new Promise((resolve) => this.process!.on('exit', resolve))
    this.process.kill(signal)
    await exited
  }
}

export const test = base.extend<{ service: Service }>({
  service: async ({}, use) => {
    const service = new Service()
    await service.start()
    await use(service)
    await service.stop('SIGKILL')
    rmSync(service.config, { recursive: true })
  },
})
