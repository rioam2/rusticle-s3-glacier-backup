import { createHash } from 'node:crypto'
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

/** CBOR, which CloudWatch answers in. Only what an alarm needs. */
const cbor = (value: string | number | boolean | object): Buffer => {
  const head = (type: number, n: number) => Buffer.from([(type << 5) | 25, n >> 8, n & 255])
  if (typeof value === 'boolean') return Buffer.from([value ? 0xf5 : 0xf4])
  if (typeof value === 'number') return head(0, value)
  if (typeof value === 'string') return Buffer.concat([head(3, Buffer.byteLength(value)), Buffer.from(value)])
  if (Array.isArray(value)) return Buffer.concat([head(4, value.length), ...value.map(cbor)])
  const entries = Object.entries(value)
  return Buffer.concat([head(5, entries.length), ...entries.flat().map(cbor)])
}

/** Answers like AWS does for the backup key and new, empty buckets. The Go tests cover the checks themselves. */
export class StandInAWS {
  /** Lets the key thaw archived data. */
  tooPowerful = false
  /** Puts an object in every bucket. */
  inUse = false
  /** Holds back answers until it is set to false. */
  waiting = false
  /** The subjects of the alerts sent by email. */
  readonly emails: string[] = []
  /** Refuses alerts by email. */
  refusesAlerts = false
  /** Whether the missed-backup alarm is on, and how many of its addresses are confirmed. */
  alarmOn = true
  confirmed = 1
  /** Refuses to say anything about alarms. */
  refusesAlarms = false
  /** The settings copy, which is empty before the first save. */
  settingsCopy = Buffer.alloc(0)
  /** Refuses to save or show the settings copy. */
  refusesCopy = false
  /** Everything it was asked. */
  asked = 0
  private server?: Server

  async start() {
    const server = (this.server = createServer(async (req, res) => {
      this.asked++
      while (this.waiting) await new Promise((resolve) => setTimeout(resolve, 50))
      const url = new URL(req.url!, 'http://aws')
      const [, bucket, key] = url.pathname.split('/')
      const answer = (status: number, body: string) => {
        res.writeHead(status, { 'Content-Type': 'application/xml' }).end(body)
      }
      if (url.pathname.endsWith('/operation/DescribeAlarms')) {
        const missedBackup = {
          AlarmName: 'rusticle-missed-backup',
          AlarmActions: ['arn:aws:sns:eu-north-1:123456789012:rusticle-alerts'],
          ActionsEnabled: this.alarmOn,
          StateValue: 'OK',
          Period: 3600,
          EvaluationPeriods: 48,
        }
        if (this.refusesAlarms) {
          res.writeHead(403, { 'Smithy-Protocol': 'rpc-v2-cbor', 'Content-Type': 'application/cbor' })
          res.end(cbor({ __type: 'AccessDenied' }))
          return
        }
        res.writeHead(200, { 'Smithy-Protocol': 'rpc-v2-cbor', 'Content-Type': 'application/cbor' })
        res.end(cbor({ MetricAlarms: [missedBackup] }))
        return
      }
      if (key === 'settings' && !this.refusesCopy) {
        const etag = () => `"${createHash('md5').update(this.settingsCopy).digest('hex')}"`
        const exists = this.settingsCopy.length > 0
        if (req.method === 'GET') return void res.writeHead(200, { ETag: etag() }).end(this.settingsCopy)
        if (exists ? req.headers['if-match'] !== etag() : req.headers['if-none-match'] !== '*')
          return answer(412, '<Error><Code>PreconditionFailed</Code></Error>')
        const chunks: Buffer[] = []
        for await (const chunk of req) chunks.push(chunk)
        this.settingsCopy = Buffer.concat(chunks)
        return void res.writeHead(200, { ETag: etag() }).end()
      }
      if (req.method === 'POST' && url.pathname === '/') {
        let form = ''
        for await (const chunk of req) form += chunk
        if (new URLSearchParams(form).get('Action') === 'GetTopicAttributes') {
          const entry = (key: string, value: number) => `<entry><key>${key}</key><value>${value}</value></entry>`
          return answer(
            200,
            `<GetTopicAttributesResponse><GetTopicAttributesResult><Attributes>${entry('SubscriptionsConfirmed', this.confirmed)}${entry('SubscriptionsPending', 1 - this.confirmed)}</Attributes></GetTopicAttributesResult></GetTopicAttributesResponse>`,
          )
        }
        if (this.refusesAlerts)
          return answer(403, '<ErrorResponse><Error><Code>AuthorizationError</Code></Error></ErrorResponse>')
        this.emails.push(new URLSearchParams(form).get('Subject')!)
        return answer(200, '<PublishResponse></PublishResponse>')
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
