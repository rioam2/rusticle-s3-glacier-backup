import { useQuery } from '@tanstack/preact-query'
import type { ComponentChildren } from 'preact'
import { connectionKey, ConnectionTest, useConnectionTest } from './connection'
import { Button } from './controls'
import { Details, Panel } from './data'
import { Banner } from './feedback'
import { Icon } from './icons'
import { KitDownload } from './recovery-kit'

type Limit = { values: number[] | null; readAt: string | null; failed: boolean }
type Connection = {
  settingsBlock: string
  keyId: string
  testedAt: string
  problem: { title: string; text: string } | null
  limits: Record<'lockDays' | 'recoveryDays' | 'missedBackupHours' | 'massDeletion', Limit>
}

const when = (time: string) =>
  new Date(time).toLocaleString([], {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
  })

const days = (values: number[]) => `${(new Set(values).size > 1 ? values : values.slice(0, 1)).join(' / ')} days`
const hours = (n: number) => (n % 24 ? `${n} h` : n === 24 ? '1 day' : `${n / 24} days`)
const limits: [keyof Connection['limits'], string, (values: number[]) => string][] = [
  ['lockDays', 'Lock length', days],
  ['recoveryDays', 'Recovery window', days],
  ['missedBackupHours', 'Missed-backup window', ([n]) => hours(n)],
  ['massDeletion', 'Mass-deletion alarm', ([files, n]) => `${files} files in ${hours(n)}`],
]

async function getConnection(): Promise<Connection> {
  const res = await fetch('/api/connection', { signal: AbortSignal.timeout(10_000) })
  if (!res.ok) throw new Error(`connection: ${res.status}`)
  return res.json()
}

/** One part of the connection, ruled off from the one above. */
const Part = ({ title, children }: { title: string; children: ComponentChildren }) => (
  <div class="mt-5 border-t border-line pt-4">
    <h3 class="type-button mb-2">{title}</h3>
    {children}
  </div>
)

export function Settings({ onSessionEnd }: { onSessionEnd: () => void }) {
  const { data: connection, isError, refetch } = useQuery({ queryKey: connectionKey, queryFn: getConnection })
  const { test, run } = useConnectionTest('/api/connection/test', onSessionEnd)
  const lead = <p class="type-lead text-muted">How Rusticle connects to AWS.</p>
  const unread = isError && (
    <Banner
      tone="danger"
      title="The settings could not be read"
      takeFocus
      actions={<Button onClick={() => refetch()}>Try again</Button>}
    >
      Your stored backups are not affected. Check that the container is running and read its log.
    </Banner>
  )
  if (!connection)
    return (
      <>
        {lead}
        {unread || <p role="status">Reading the settings…</p>}
      </>
    )
  const { problem } = connection
  return (
    <>
      {lead}
      {unread}
      <section class="max-w-[900px]" aria-labelledby="connection">
        <Panel>
          <h2 id="connection">Connection to AWS</h2>
          <p class="mt-1.5 mb-3.5 max-w-[700px] text-muted">
            How Rusticle reaches your repositories. The settings block holds no secrets. The backup key is the one key
            Rusticle stores.
          </p>
          <div class="flex gap-2">
            <Icon name={problem ? 'cross' : 'check'} size={18} class={problem ? 'text-danger' : 'text-ok'} />
            <p>
              <b>{problem ? 'The last test failed.' : 'Connected.'}</b>{' '}
              <span class="text-muted">
                Tested {when(connection.testedAt)}.{' '}
                {!problem && 'The backup key cannot read archived data or delete permanently.'}
              </span>
            </p>
          </div>
          <Part title="Settings block">
            <pre class="type-data rounded-control border border-line bg-ground px-3 py-2.5 wrap-anywhere whitespace-pre-wrap text-muted">
              {JSON.stringify(JSON.parse(connection.settingsBlock), null, 2)}
            </pre>
          </Part>
          <Part title="Backup key">
            <Details
              rows={[
                [
                  'Key ID',
                  <span key="id" class="type-data">
                    {connection.keyId}
                  </span>,
                ],
                ['Key secret', 'Stored encrypted, never shown'],
              ]}
            />
            <div class="mt-3 flex flex-col items-start gap-4">
              <Button icon="refresh" busy={test.busy} onClick={() => run({})}>
                {test.busy ? 'Testing…' : 'Test the connection'}
              </Button>
              <div class="w-full empty:hidden [&>*+*]:mt-4">
                {/* The stored result, until a new test replaces it. */}
                <ConnectionTest
                  test={test.busy || test.failed || test.checks ? test : { problem }}
                  passed="Rusticle can reach every repository."
                />
              </div>
            </div>
          </Part>
          <Part title="Limits AWS enforces">
            <dl>
              {limits.map(([name, label, text]) => {
                const { values, readAt, failed } = connection.limits[name]
                return (
                  <div
                    key={name}
                    class="grid items-center gap-x-3.5 border-t border-line py-2.5 desktop:grid-cols-[180px_200px_minmax(0,1fr)]"
                  >
                    <dt class="text-muted">{label}</dt>
                    <dd class="type-data">{values ? text(values) : 'Unknown'}</dd>
                    <dd class="type-caption text-muted">
                      {!readAt
                        ? 'The latest read failed.'
                        : failed
                          ? `Last known, read ${when(readAt)}. The latest read failed.`
                          : `Read from AWS ${when(readAt)}`}
                    </dd>
                  </div>
                )
              })}
            </dl>
            <p class="type-caption mt-2 text-muted">
              Read from AWS with each connection test. To change one, change it in Terraform, then test the connection.
            </p>
          </Part>
        </Panel>
      </section>
      <section class="max-w-[900px]" aria-labelledby="recovery-kit">
        <Panel>
          <h2 id="recovery-kit">Recovery kit</h2>
          <p class="mt-1.5 mb-3.5 max-w-[700px] text-muted">
            The recovery kit holds the repository password, the settings block and restore instructions for every
            storage class, including unused ones. It holds <b>no AWS keys</b>. Download it again to keep a current copy
            somewhere other than this NAS.
          </p>
          <KitDownload onSessionEnd={onSessionEnd} />
        </Panel>
      </section>
    </>
  )
}
