import { AlertSettings } from './alerts'
import { ConnectionTest } from './connection'
import { Button } from './controls'
import { Details, Panel, Part } from './data'
import { Banner } from './feedback'
import { hours, when } from './format'
import { Crumbs } from './frame'
import { Icon } from './icons'
import { useConnection, useConnectionTest, type Connection } from './queries'
import { KitDownload } from './recovery-kit'

const days = (values: number[]) => `${(new Set(values).size > 1 ? values : values.slice(0, 1)).join(' / ')} days`
const limits: [keyof Connection['limits'], string, (values: number[]) => string][] = [
  ['lockDays', 'Lock length', days],
  ['recoveryDays', 'Recovery window', days],
  ['missedBackupHours', 'Missed-backup window', ([n]) => hours(n)],
  ['massDeletion', 'Mass-deletion alarm', ([files, n]) => `${files} files in ${hours(n)}`],
]

type SectionProps = { onSessionEnd: () => void }

function ConnectionSettings({ onSessionEnd }: SectionProps) {
  const { data: connection, isError, refetch } = useConnection()
  const { test, run } = useConnectionTest('/api/connection/test', onSessionEnd)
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
  if (!connection) return unread || <p role="status">Reading the settings…</p>
  const { problem } = connection
  return (
    <>
      {unread}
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
            {!problem && 'The backup key cannot thaw archived data or delete permanently.'}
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
    </>
  )
}

const KitSettings = ({ onSessionEnd }: SectionProps) => (
  <>
    <p class="mt-1.5 mb-3.5 max-w-[700px] text-muted">
      The recovery kit holds the repository password, the settings block and restore instructions for every storage
      class, including unused ones. It holds <b>no AWS keys</b>. Download it again to keep a current copy somewhere
      other than this NAS.
    </p>
    <KitDownload onSessionEnd={onSessionEnd} />
  </>
)

const sections = [
  { id: 'connection', title: 'Connection to AWS', Content: ConnectionSettings },
  { id: 'alerts', title: 'Alerts', Content: AlertSettings },
  { id: 'recovery-kit', title: 'Recovery kit', Content: KitSettings },
]

/** Every section, or only the one with this id. A phone starts with a list of them. */
export function Settings({ section, onSessionEnd }: SectionProps & { section?: string }) {
  const only = sections.find((s) => s.id === section)
  if (only)
    return (
      <>
        <h1 class="sr-only">Settings</h1>
        <Crumbs trail={[{ name: 'Settings', href: '/settings' }]} />
        <section class="max-w-[900px]" aria-labelledby={only.id}>
          <h2 id={only.id} class="type-display">
            {only.title}
          </h2>
          <only.Content onSessionEnd={onSessionEnd} />
        </section>
      </>
    )
  return (
    <>
      <h1>Settings</h1>
      <p class="type-lead text-muted max-desktop:hidden">How Rusticle connects and alerts you.</p>
      <p class="type-lead text-muted desktop:hidden">Each section opens on its own page.</p>
      <ul class="border-b border-line desktop:hidden">
        {sections.map(({ id, title }) => (
          <li key={id} class="border-t border-line">
            <a class="flex min-h-13 items-center justify-between gap-3 px-1" href={`/settings/${id}`}>
              {title}
              <Icon name="chevron" class="text-muted" />
            </a>
          </li>
        ))}
      </ul>
      {sections.map(({ id, title, Content }) => (
        <section key={id} class="max-w-[900px] max-desktop:hidden" aria-labelledby={id}>
          <Panel>
            <h2 id={id}>{title}</h2>
            <Content onSessionEnd={onSessionEnd} />
          </Panel>
        </section>
      ))}
    </>
  )
}
