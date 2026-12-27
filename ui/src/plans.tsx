import { Fragment, type ComponentChildren } from 'preact'
import { useState } from 'preact/hooks'
import { Actions, Button, Switch } from './controls'
import { Details, EmptyState, Panel, Progress, Row, Table } from './data'
import { Banner } from './feedback'
import { count, duration, sentence, size, when } from './format'
import { beforeFirstUpload, classFacts, classOf, planStatus, runningRun, type Plan, type Run } from './plan-data'
import { useConnection, usePlans, useRun, useSetEnabled, useSourceSize, useSources, useStartRun } from './queries'
import { saveFile } from './save-file'
import { everyTime, nextRun, scheduleName, whenThere, zoneNote } from './schedule'
import { NoAnswer } from './sign-in'
import { MetaChip, StatusChip, storageClasses, StorageClassName } from './status'

/** now is the service's clock, because this computer's may differ. */
export type PageProps = { now?: string; onSessionEnd: () => void }

const tones = { failed: 'danger', interrupted: 'warn', succeededWithWarnings: 'warn' } as const
/** What went wrong in a run, if anything did. */
function RunProblem({ run, actions }: { run: Run; actions?: ComponentChildren }) {
  if (!run.problem) return null
  return (
    <Banner tone={tones[run.result as keyof typeof tones]} title={run.problem.title} actions={actions}>
      {run.problem.text}
    </Banner>
  )
}

/** Starts a plan, and says so if that failed. */
function useRunNow(onSessionEnd: () => void) {
  const { mutate, data, isError, isPending, variables } = useStartRun(onSessionEnd)
  return {
    start: mutate,
    starting: isPending ? variables : undefined,
    problem: isError ? (
      <NoAnswer />
    ) : (
      data && (
        <Banner tone="info" title="The backup did not start" takeFocus>
          {sentence(data)} Your stored backups are not affected. Run the plan again once that is settled.
        </Banner>
      )
    ),
  }
}

/** Enables or disables a plan, and says so if that failed. */
function useEnabled(onSessionEnd: () => void) {
  const { mutate, data, isError, isPending, variables } = useSetEnabled(onSessionEnd)
  return {
    set: mutate,
    changing: isPending ? variables : undefined,
    problem: isError ? (
      <NoAnswer />
    ) : (
      data && (
        <Banner tone="danger" title={`Could not ${variables!.enabled ? 'enable' : 'disable'} the plan`} takeFocus>
          {data} Nothing was changed, and your stored backups are not affected.
        </Banner>
      )
    ),
  }
}

/** Why a plan can't be started now. */
function busyReason(plan: Plan, running?: Run) {
  switch (planStatus(plan)) {
    case 'running':
      return 'Already running.'
    case 'queued':
      return `Already queued${running ? ` behind the ${running.settings.name} backup` : ''}. It starts by itself.`
    case 'disabled':
      return 'Run now is off while the plan is disabled. Enable it first.'
  }
}

/** When a run started, and how long its plan waited for that. */
const startOf = ({ startedAt, queuedAt, queuedBehind }: Run) =>
  when(startedAt * 1000) +
  (queuedAt && startedAt > queuedAt
    ? `, after ${duration(startedAt - queuedAt)} queued${queuedBehind && ` behind ${queuedBehind}`}`
    : '')

/** From here on, a first upload is worth a warning: about 4 hours at 50 Mbit/s. */
const largeUpload = 100e9

/** Shown before a plan's first backup, which uploads everything. */
export function LargeFirstUpload({ bytes = 0 }: { bytes?: number }) {
  const { data: connection } = useConnection()
  const hours = connection?.limits.missedBackupHours.values?.[0]
  if (bytes < largeUpload) return null
  return (
    <Banner tone="warn" title={`The first upload is large: about ${size(bytes)}`}>
      Backups run one at a time, so every other plan waits while this one uploads. At 50 Mbit/s, an example speed, this
      takes about {duration((bytes * 8) / 50e6)}. A snapshot is only written when a backup ends, so if it takes longer
      than your {hours && `${hours}-hour `}missed-backup window, AWS may send its missed-backup alarm. That is expected
      here. To keep your small plans protected, run them first, then this one.
    </Banner>
  )
}

/** The way to this page from the plans. here is the page itself. */
export const Crumbs = ({ plan, here }: { plan?: { id: number; name: string }; here: string }) => (
  <nav aria-label="Breadcrumb" class="-mb-2 flex flex-wrap items-center gap-x-2">
    {[{ name: 'Plans', href: '/plans' }, ...(plan ? [{ name: plan.name, href: `/plans/${plan.id}` }] : [])].map(
      ({ name, href }) => (
        <Fragment key={href}>
          <a
            class="inline-flex min-h-touch items-center wrap-anywhere text-muted underline underline-offset-3"
            href={href}
          >
            {name}
          </a>
          <span class="text-muted" aria-hidden="true">
            /
          </span>
        </Fragment>
      ),
    )}
    <span class="wrap-anywhere">{here}</span>
  </nav>
)

export const Section = ({ title, note, children }: { title: string; note?: string; children: ComponentChildren }) => (
  <section class="flex flex-col gap-3 border-t border-line pt-5 pb-1">
    <h2>{title}</h2>
    {note && <p class="text-muted">{note}</p>}
    {children}
  </section>
)

export const HowToMount = ({ title }: { title: string }) => (
  <Banner tone="info" title={title}>
    Mount it read-only under /source in your Compose file or Unraid template, then restart Rusticle. For example:{' '}
    <code>/mnt/user/photos:/source/photos:ro</code>
  </Banner>
)

/** The page's content beside notes, or above them where there is little room. */
export function Columns({ aside, children }: { aside: ComponentChildren; children: ComponentChildren }) {
  return (
    <div class="grid gap-x-14 gap-y-8 min-[1000px]:grid-cols-[minmax(0,1fr)_300px]">
      <div class="flex min-w-0 flex-col gap-4">{children}</div>
      {aside}
    </div>
  )
}

export const NotFound = ({ what }: { what: string }) => (
  <>
    <h1>No such {what}</h1>
    <p>Nothing was deleted. The address may be wrong.</p>
    <Actions>
      <Button href="/plans">See all plans</Button>
    </Actions>
  </>
)

/** readAt is when the data that is still on screen was read, or 0 if there is none. */
export const NotRead = ({ title, readAt = 0, onRetry }: { title: string; readAt?: number; onRetry: () => void }) => (
  <Banner
    tone="danger"
    title={title}
    takeFocus
    actions={
      <Button kind="primary" icon="refresh" onClick={onRetry}>
        {readAt ? 'Refresh' : 'Try again'}
      </Button>
    }
  >
    Rusticle did not answer. {!!readAt && `Showing what was read ${when(readAt)}. `}Your plans and stored backups are
    not affected. Try again in a moment.
  </Banner>
)

const waiting = (running?: Run) =>
  running
    ? `Waiting for the ${running.settings.name} backup to finish. It starts by itself, no need to press anything.`
    : 'It starts in a moment.'

/** The line under a plan in the list. */
function statusLine(plan: Plan, running?: Run) {
  const [run] = plan.runs
  const last = plan.lastSnapshotAt ? ` The last good backup ended ${when(plan.lastSnapshotAt * 1000)}.` : ''
  switch (planStatus(plan)) {
    case 'queued':
      return { text: waiting(running) }
    case 'disabled':
      return {
        text: `Disabled. No new backups until you enable it.${last || ' Nothing is stored for it yet.'}`,
        look: 'font-semibold text-warn',
      }
    case 'noBackupYet':
      return { text: `The first backup has not run. Run it now, or it starts ${whenThere(plan.nextRunAt!)}.` }
    case 'running':
      return { text: `Backing up now. Started ${when(run.startedAt * 1000)}.${last}` }
    case 'succeeded':
      return {
        text: `Last backup succeeded ${when(run.startedAt * 1000)}, ${duration(run.endedAt! - run.startedAt)}, ${size(run.added)} added.`,
      }
    case 'succeededWithWarnings':
      return {
        text: `${run.problem!.title}. Everything else was backed up. See the run.`,
        look: 'font-semibold text-warn',
      }
    default:
      return {
        text: `${run.problem!.title}. Your stored backups are not affected.${last} Open the plan to see what to do.`,
        look: `font-semibold ${run.result === 'failed' ? 'text-danger' : 'text-warn'}`,
      }
  }
}

export function Plans({ now, onSessionEnd }: PageProps) {
  const { data: plans, isError, dataUpdatedAt, refetch } = usePlans()
  const { start, starting, problem } = useRunNow(onSessionEnd)
  const enabled = useEnabled(onSessionEnd)
  const create = (
    <Button kind="primary" icon="folder" href="/plans/new">
      Create a plan
    </Button>
  )
  const running = plans && runningRun(plans)
  return (
    <>
      <div class="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1>Plans</h1>
          {!!plans?.length && (
            <p class="type-lead mt-2 text-muted">
              Each plan has its own folders, exclusions and schedule. {count(plans.length, 'plan')}.
            </p>
          )}
        </div>
        {!!plans?.length && create}
      </div>
      {isError && <NotRead title="Could not load plans" readAt={dataUpdatedAt} onRetry={refetch} />}
      {problem}
      {enabled.problem}
      {!plans && !isError && <p role="status">Reading the plans…</p>}
      {plans?.length === 0 && (
        <EmptyState icon="folder" title="No plans yet" action={create}>
          A plan chooses folders, a storage class and a schedule. Until one exists, nothing is backed up.
        </EmptyState>
      )}
      {!!plans?.length && (
        <ul class="border-line desktop:rounded-control desktop:border desktop:bg-surface">
          {plans.map((plan) => {
            const { text, look = 'text-muted' } = statusLine(plan, running)
            const status = planStatus(plan)
            return (
              <li
                key={plan.id}
                class="grid gap-x-8 gap-y-3 border-line py-5 max-desktop:border-t desktop:grid-cols-[minmax(0,1fr)_170px_200px_170px] desktop:px-4 desktop:not-first:border-t"
              >
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <h2 class="min-w-0 wrap-anywhere">
                      <a
                        class="inline-flex min-h-touch items-center underline underline-offset-4"
                        href={`/plans/${plan.id}`}
                      >
                        {plan.name}
                      </a>
                    </h2>
                    <StatusChip status={status} />
                  </div>
                  {plan.folders.map((f) => (
                    <p key={f} class="type-data wrap-anywhere text-muted">
                      {f}
                    </p>
                  ))}
                  <p class={`mt-2 wrap-anywhere ${look}`}>{text}</p>
                </div>
                <p class="desktop:pt-2.5">
                  <StorageClassName of={classOf[plan.storageClass]} />
                </p>
                <div class="desktop:pt-2.5">
                  <p>{scheduleName(plan.schedule)}</p>
                  <p class="text-muted">
                    {status === 'queued'
                      ? `Queued since ${when(plan.queuedAt! * 1000)}`
                      : plan.nextRunAt
                        ? `Next ${nextRun(plan.nextRunAt, now)}`
                        : 'Will not run'}
                  </p>
                </div>
                <div class="flex flex-col gap-1 [&_button]:w-full">
                  {status === 'disabled' ? (
                    <Button
                      icon="play"
                      busy={enabled.changing?.plan === plan.id}
                      onClick={() => enabled.set({ plan: plan.id, enabled: true })}
                    >
                      Enable plan
                    </Button>
                  ) : (
                    <Button
                      icon="run"
                      kind={plan.runs.length ? 'secondary' : 'primary'}
                      busy={starting === plan.id}
                      disabledReason={busyReason(plan, running)}
                      onClick={() => start(plan.id)}
                    >
                      Run now
                    </Button>
                  )}
                  {running?.plan === plan.id && (
                    <Button kind="link" href={`/runs/${running.id}`}>
                      See the run
                    </Button>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </>
  )
}

const folders = (paths: string[]) => (
  <span class="type-data">
    {paths.map((p) => (
      <span key={p} class="block">
        {p}
      </span>
    ))}
  </span>
)
const Fact = ({ name, value, note }: { name: string; value: string; note?: string }) => (
  <div class="border-t border-line py-3">
    <h3 class="type-overline text-muted">{name}</h3>
    <p class="type-title mt-1 font-mono font-normal">{value}</p>
    {note && <p class="type-caption mt-1 text-muted">{note}</p>}
  </div>
)

export function PlanPage({ id, now, onSessionEnd }: PageProps & { id: number }) {
  const { data: plans, isError, dataUpdatedAt, refetch } = usePlans()
  const { start, starting, problem } = useRunNow(onSessionEnd)
  const enabled = useEnabled(onSessionEnd)
  const { data: sources } = useSources()
  const [helpOpen, setHelpOpen] = useState(false)
  const plan = plans?.find((p) => p.id === id)
  const { data: firstUpload } = useSourceSize(plan?.enabled && beforeFirstUpload(plan) ? plan.folders : [])
  if (!plan) {
    if (plans) return <NotFound what="plan" />
    return (
      <>
        <h1>Plan</h1>
        {isError ? (
          <NotRead title="Could not load the plan" onRetry={refetch} />
        ) : (
          <p role="status">Reading the plan…</p>
        )}
      </>
    )
  }
  const [latest] = plan.runs
  const storageClass = classOf[plan.storageClass]
  const facts = Object.fromEntries(classFacts[storageClass])
  const running = runningRun(plans!)
  const reason = busyReason(plan, running)
  const isOn = enabled.changing?.enabled ?? plan.enabled
  const folderMissing =
    latest?.result === 'failed' &&
    sources &&
    plan.folders.some((f) => !sources.folders.some((s) => `${f}/`.startsWith(`${s.path}/`)))
  const run = (
    <Button kind="primary" icon="run" busy={starting === id} disabledReason={reason} onClick={() => start(id)}>
      Run now
    </Button>
  )
  return (
    <Columns
      aside={
        <aside aria-labelledby="storage">
          <h2 id="storage" class="type-overline mb-3 text-muted">
            Storage
          </h2>
          <Fact name="Restore wait" value={facts['Restore wait'].split('. ')[0]} />
          <Fact
            name="Minimum charge"
            value={facts['Minimum charge']}
            note={`Data deleted sooner is billed for ${facts['Minimum charge']} anyway.`}
          />
        </aside>
      }
    >
      <Crumbs here={plan.name} />
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <h1 class="min-w-0 wrap-anywhere">{plan.name}</h1>
        <StatusChip status={planStatus(plan)} />
      </div>
      <p class="type-lead wrap-anywhere text-muted">
        Backs up {plan.folders.join(', ')} {everyTime(plan.schedule)} to {storageClasses[storageClass].name}
        {!plan.enabled && ', when enabled'}.
      </p>
      {isError && <NotRead title="Could not load the plan" readAt={dataUpdatedAt} onRetry={refetch} />}
      {problem}
      {enabled.problem}
      <Actions>
        {run}
        <Button href={`/plans/${id}/edit`}>Edit plan</Button>
        <span class="inline-flex flex-wrap items-center gap-x-3 text-muted">
          <Switch checked={isOn} onChange={(on) => enabled.set({ plan: id, enabled: on })}>
            Enabled
          </Switch>
          {isOn ? 'Turn off to stop its backups. Snapshots are kept.' : 'Turn on to resume the schedule.'}
        </span>
      </Actions>
      {!plan.enabled && (
        <Banner
          tone="warn"
          title="This plan is disabled and is not protecting new changes"
          actions={
            <Button
              kind="primary"
              icon="play"
              busy={!!enabled.changing}
              onClick={() => enabled.set({ plan: id, enabled: true })}
            >
              Enable plan
            </Button>
          }
        >
          No new snapshots until you enable it.{' '}
          {plan.lastSnapshotAt
            ? `The last good backup ended ${when(plan.lastSnapshotAt * 1000)}. Existing snapshots are kept.`
            : 'Nothing is stored for it yet.'}
        </Banner>
      )}
      <LargeFirstUpload bytes={firstUpload} />
      {latest ? (
        <>
          <RunProblem
            run={latest}
            actions={
              folderMissing && (
                <Button expanded={helpOpen} onClick={() => setHelpOpen(!helpOpen)}>
                  Show how to mount a folder
                </Button>
              )
            }
          />
          {folderMissing && helpOpen && <HowToMount title="How to mount a folder" />}
          <Section title="Latest backup">
            <Panel>
              <Details
                rows={[
                  [
                    'Result',
                    <span key="result" class="flex flex-wrap items-center gap-2">
                      <StatusChip status={latest.result} />
                      {latest.endedAt && `in ${duration(latest.endedAt - latest.startedAt)}`}
                    </span>,
                  ],
                  ['Started', startOf(latest)],
                  ...(latest.snapshot
                    ? ([
                        ['Added', size(latest.added)],
                        ['Snapshot', `${latest.snapshot.slice(0, 8)}, ${count(latest.changed, 'file')} new or changed`],
                      ] as [string, string][])
                    : []),
                  ...(!latest.snapshot && plan.lastSnapshotAt
                    ? ([['Last good backup', when(plan.lastSnapshotAt * 1000)]] as [string, string][])
                    : []),
                  ...(plan.queuedAt || plan.nextRunAt
                    ? ([['Next backup', plan.queuedAt ? waiting(running) : nextRun(plan.nextRunAt!, now)]] as [
                        string,
                        string,
                      ][])
                    : []),
                ]}
              />
              <div class="mt-3">
                <Button href={`/runs/${latest.id}`}>See the run</Button>
              </div>
            </Panel>
          </Section>
        </>
      ) : (
        plan.enabled && (
          <Banner tone="info" title="No backup has run yet">
            Nothing is stored for this plan, so there is nothing to restore.{' '}
            {plan.queuedAt ? waiting(running) : `The first backup starts ${whenThere(plan.nextRunAt!)}, or run it now.`}
            {firstUpload !== undefined &&
              ` The first upload is up to ${size(firstUpload)}, an estimate from the folder size.`}
          </Banner>
        )
      )}
      <Section title="Settings" note="A run uses the settings it started with. Edits apply from the next run.">
        <Panel>
          <Details
            rows={[
              ['Folders', folders(plan.folders)],
              [
                'Exclusions',
                <>
                  {plan.exclusions.length ? folders(plan.exclusions) : 'None'}
                  <span class="type-caption mt-1 block text-muted">Rusticle’s own cache is always excluded.</span>
                </>,
              ],
              [
                'Schedule',
                <>
                  {scheduleName(plan.schedule)}
                  <span class="type-caption mt-1 block text-muted">{zoneNote(now)}</span>
                </>,
              ],
              [
                'Storage class',
                <>
                  <StorageClassName of={storageClass} />
                  <span class="type-caption mt-1 block text-muted">
                    {facts['Storage']}, an estimate for N. Virginia, December 2026.
                  </span>
                </>,
              ],
            ]}
          />
        </Panel>
      </Section>
      {plan.runs.length > 0 && (
        <Section title="Recent runs">
          <Table label="Recent runs" columns={['Started', 'Result', 'Took', 'Added']}>
            {plan.runs.map((r) => (
              <Row key={r.id} href={`/runs/${r.id}`} name={when(r.startedAt * 1000)}>
                <td>
                  <StatusChip status={r.result} />
                </td>
                <td class="type-data">{r.endedAt ? duration(r.endedAt - r.startedAt) : '–'}</td>
                <td class="type-data">{r.snapshot ? size(r.added) : '–'}</td>
              </Row>
            ))}
          </Table>
        </Section>
      )}
    </Columns>
  )
}

export function RunPage({ id, now, onSessionEnd }: PageProps & { id: number }) {
  const { data: run, isError, dataUpdatedAt, refetch } = useRun(id)
  const { data: plans } = usePlans()
  const { start, starting, problem } = useRunNow(onSessionEnd)
  if (run === null) return <NotFound what="run" />
  if (!run)
    return (
      <>
        <h1>Run</h1>
        {isError ? <NotRead title="Could not load the run" onRetry={refetch} /> : <p role="status">Reading the run…</p>}
      </>
    )
  const { settings, startedAt, endedAt, result, unreadFiles = [] } = run
  const started = when(startedAt * 1000)
  const plan = plans?.find((p) => p.id === run.plan)
  return (
    <Columns
      aside={
        run.snapshot && (
          <aside aria-labelledby="result">
            <h2 id="result" class="type-overline mb-3 text-muted">
              Result
            </h2>
            <h3 class="type-overline border-t border-line pt-3 text-muted">What it did</h3>
            <p class="mt-1 wrap-anywhere">
              Added one snapshot to {settings.name}. Rusticle found it in the repository afterwards.
            </p>
          </aside>
        )
      }
    >
      <Crumbs plan={{ id: run.plan, name: plan?.name ?? settings.name }} here={`Backup · ${started}`} />
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <h1 class="min-w-0 wrap-anywhere">{settings.name}</h1>
        <span role="status">
          <StatusChip status={result} />
        </span>
      </div>
      <div>
        <MetaChip>
          <StorageClassName of={classOf[settings.storageClass]} />
        </MetaChip>
      </div>
      {isError && <NotRead title="Could not load the run" readAt={dataUpdatedAt} onRetry={refetch} />}
      {problem}
      <RunProblem
        run={run}
        actions={
          unreadFiles.length ? (
            <Button
              icon="download"
              onClick={() =>
                saveFile(
                  new Blob([unreadFiles.map((f) => `${f.path}\t${f.reason}\n`).join('')], { type: 'text/plain' }),
                  `rusticle-run-${id}-unread.txt`,
                )
              }
            >
              Download the list
            </Button>
          ) : (
            !run.snapshot && (
              <>
                <Button kind="primary" href={`/plans/${run.plan}`}>
                  Open plan
                </Button>
                <Button
                  busy={starting !== undefined}
                  disabledReason={plan && busyReason(plan, runningRun(plans!))}
                  onClick={() => start(run.plan)}
                >
                  Run plan now
                </Button>
              </>
            )
          )
        }
      />
      {unreadFiles.length > 0 && (
        <>
          <Panel>
            <ul aria-label="Files that could not be read">
              {unreadFiles.map((f, n) => (
                <li
                  key={n}
                  class="grid gap-x-5 border-line py-2 not-first:border-t desktop:grid-cols-[minmax(0,1fr)_180px]"
                >
                  <span class="wrap-anywhere">{f.path}</span>
                  <span class="type-data text-muted">{f.reason || 'rustic gave no reason'}</span>
                </li>
              ))}
            </ul>
          </Panel>
          {run.unread > unreadFiles.length && (
            <p class="text-muted">
              {unreadFiles.length.toLocaleString()} of {run.unread.toLocaleString()} are listed.
            </p>
          )}
        </>
      )}
      <Panel>
        {result === 'running' && (
          <div class="mb-3">
            <Progress
              label="Backing up"
              end={now && duration(Date.parse(now) / 1000 - startedAt)}
              note="The page updates by itself. You can close it, and the backup goes on."
            />
          </div>
        )}
        <Details
          rows={[
            ['Started', startOf(run)],
            ...(endedAt
              ? ([['Finished', `${when(endedAt * 1000)}, took ${duration(endedAt - startedAt)}`]] as [string, string][])
              : []),
            ['Folders', folders(settings.folders)],
            ...(settings.exclusions.length
              ? ([['Exclusions', folders(settings.exclusions)]] as [string, ComponentChildren][])
              : []),
            ...(run.snapshot
              ? ([
                  ['Files', `${run.files.toLocaleString()} scanned, ${run.changed.toLocaleString()} new or changed`],
                  ['Added to repository', size(run.added)],
                  ['Snapshot', run.snapshot.slice(0, 8)],
                ] as [string, string][])
              : []),
          ]}
        />
      </Panel>
      {run.output && (
        <section>
          <h2 class="type-overline mb-2 text-muted">Last messages from rustic</h2>
          <pre class="type-data rounded-control border border-line bg-ground p-3 wrap-anywhere whitespace-pre-wrap">
            {run.output}
          </pre>
        </section>
      )}
    </Columns>
  )
}
