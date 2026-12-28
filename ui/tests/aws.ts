import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'

export const settingsBlock = JSON.stringify({
  version: 1,
  region: 'eu-north-1',
  repositories: [
    { class: 'GLACIER_IR', hot: 'example-ir-hot', cold: 'example-ir-cold' },
    { class: 'DEEP_ARCHIVE', hot: 'example-da-hot', cold: 'example-da-cold' },
  ],
  settings_bucket: 'example-settings',
})
export const keyId = 'AKIAIOSFODNN7EXAMPLE'
export const secretKey = 'wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY'

/** Answers like AWS does for the backup key and new, empty buckets. The Go tests cover the checks themselves. */
export class StandInAWS {
  /** Lets the key thaw archived data. */
  tooPowerful = false
  /** Puts an object in every bucket. */
  inUse = false
  /** Holds back answers until it is set to false. */
  waiting = false
  private server?: Server

  async start() {
    const server = (this.server = createServer(async (req, res) => {
      while (this.waiting) await new Promise((resolve) => setTimeout(resolve, 50))
      const url = new URL(req.url!, 'http://aws')
      const [, bucket, key] = url.pathname.split('/')
      const answer = (status: number, body: string) => {
        res.writeHead(status, { 'Content-Type': 'application/xml' }).end(body)
      }
      if (req.method === 'GET' && bucket && !key && url.searchParams.has('list-type')) {
        const contents =
          this.inUse && !url.searchParams.get('prefix') ? '<Contents><Key>config</Key><Size>1</Size></Contents>' : ''
        answer(200, `<ListBucketResult>${contents}</ListBucketResult>`)
      } else if (req.method === 'POST' && url.searchParams.has('restore') && this.tooPowerful)
        answer(404, '<Error><Code>NoSuchKey</Code></Error>')
      else answer(403, '<Error><Code>AccessDenied</Code></Error>')
    }))
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    return `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  }

  stop() {
    this.server?.closeAllConnections()
    this.server?.close()
  }
}
