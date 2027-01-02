import type { ComponentChildren } from 'preact'
import { useState } from 'preact/hooks'
import { CancelRun, LeaveQueue } from './cancel-run'
import { Actions, Button, Switch } from './controls'
import { Details, EmptyState, Panel, Progress, Row, Stepper, Table } from './data'
import { Banner } from './feedback'
import { Crumbs } from './frame'
import { count, duration, sentence, size, timeLeft, when } from './format'
import { percentOf, type ServiceState } from './live'
import { MissingFiles } from './missing-files'
import {
  beforeFirstUpload,
  classFacts,
  classOf,
  maxRetries,
  neverStarted,
  planStatus,
  runningRun,
  runStatus,
  runSteps,
  type Plan,
  type Run,
} from './plan-data'
import {
  useConnection,
  useDocker,
  usePlans,
  useRun,
  useSetEnabled,
  useSourceSize,
  useSources,
  useStartRun,
  useUploadLimit,
} from './queries'
import { RunLog } from './run-log'
import { saveFile } from './save-file'
import { everyTime, nextRun, scheduleName, whenThere, zoneNote } from './schedule'
import { NoAnswer } from './sign-in'
import { MetaChip, StatusChip, storageClasses, StorageClassName } from './status'

/** now is the service's clock, because this computer's may differ. */
export type PageProps = { now?: string; onSessionEnd: () => void }

const tones = { failed: 'danger', interrupted: 'warn', succeededWithWarnings: 'warn', cancelled: 'info' } as const
/** What went wrong in a run, if anything did. */
function RunProblem({ run, plan, actions }: { run: Run; plan?: Plan; actions?: ComponentChildren }) {
  if (!run.problem) return null
  const settled =
    run.dropped &&
    (run.dropConfirmedAt
      ? ` You confirmed this drop ${when(run.dropConfirmedAt * 1000)}.`
      : plan && plan.drop !== run.id && ' A newer backup was made since, so this one has nothing to confirm.')
  return (
    <Banner tone={tones[run.result as keyof typeof tones]} title={run.problem.title} actions={actions}>
      {run.problem.text}
      {settled}
      {run.retryAt && ` Rusticle also tries again by itself ${when(run.retryAt * 1000)}.`}
      {run.result === 'failed' && run.retry === maxRetries && ` All ${maxRetries} retries failed.`}
      {run.result === 'failed' &&
        !!plan?.containers.length &&
        ' Rusticle doesn’t try it again before the plan’s next time, because the plan stops containers.'}
    </Banner>
  )
}

/** Says which containers are still down, or may be. */
function ContainersDown({ containers = [], result }: Run) {
  const failed = containers.filter((c) => c.problem)
  const unknown = result === 'running' ? [] : containers.filter((c) => !c.problem && !c.startedAt)
  return (
    <>
      {failed.length > 0 && (
        <Banner
          tone="danger"
          title={
            failed.length === 1
              ? `The container ${failed[0].name} did not start again`
              : `${failed.length} containers did not start again`
          }
        >
          <ul>
            {failed.map((c) => (
              <li key={c.name}>
                {c.name}: {c.problem}
              </li>
            ))}
          </ul>
          Your stored backups are not affected. Correct that, then start them yourself.
        </Banner>
      )}
      {unknown.length > 0 && (
        <Banner tone="warn" title="Some containers may still be stopped">
          Rusticle has not started these again yet: {unknown.map((c) => c.name).join(', ')}. Your stored backups are not
          affected. It keeps trying while Docker doesn’t answer, and sends an alert after 5 minutes. You can also start
          them yourself.
        </Banner>
      )}
    </>
  )
}

/** What became of the containers that a run stopped, or undefined if it stopped none. */
function containersNote({ containers = [], result }: Run) {
  if (!containers.length) return
  const since = containers[0].stoppedAt
  const started = containers.flatMap((c) => c.startedAt ?? [])
  if (result === 'running' && !started.length)
    return `${containers.length} stopped since ${when(since * 1000)}. They start again as soon as the backup ends, or when the plan’s time limit is over.`
  const last = Math.max(...started)
  if (started.length === containers.length)
    return `${started.length} stopped for ${duration(last - since)} and restarted. ${['It was', 'Both were'][started.length - 1] ?? 'All were'} running again on ${when(last * 1000)}.`
  return `${containers.length} stopped on ${when(since * 1000)}, ${started.length} restarted.`
}

/** Starts a plan, and says so if that failed. */
export function useRunNow(onSessionEnd: () => void) {
  const { mutate, data, isError, isPending, variables } = useStartRun(onSessionEnd)
  return {
    start: mutate,
    starting: isPending ? variables.plan : undefined,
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
export function useEnabled(onSessionEnd: () => void) {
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
    case 'stalled':
      return 'Already running.'
    case 'queued':
      // Started by hand, it waits as long as it takes.
      if (plan.skipsAt) return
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

/** For the chip. In whole hours, because a change on a run's page is read out. */
export const stalledFor = (now?: string, run?: Run) =>
  now && run?.stalledSince ? `${Math.floor((Date.parse(now) / 1000 - run.stalledSince) / 3600)} h` : undefined

/** How long ago the last backup that succeeded ended, or undefined without one. */
export const lateFor = ({ lastBackupAt }: Plan, now: string) =>
  lastBackupAt ? count(Math.max(1, Math.floor((Date.parse(now) / 1000 - lastBackupAt) / 86_400)), 'day') : undefined

/** What the plan does now or how its last run ended, but never instead of being late. */
const PlanChip = ({ plan, now }: { plan: Plan; now?: string }) =>
  plan.health === 'late' ? (
    <StatusChip status="late" detail={now && lateFor(plan, now)} />
  ) : (
    <StatusChip status={planStatus(plan)} detail={stalledFor(now, plan.runs[0])} />
  )

/** From here on, a first upload is worth a warning. In seconds. */
const longUpload = 4 * 3600
const exampleSpeed = 50 // Mbit/s

/** Shown before a plan's first backup, which uploads everything. */
export function LargeFirstUpload({ bytes = 0 }: { bytes?: number }) {
  const { data: connection } = useConnection()
  const { data: limit } = useUploadLimit()
  const hours = connection?.limits.missedBackupHours.values?.[0]
  // A limit above the example says nothing about how fast the connection is.
  const limited = !!limit && limit < exampleSpeed
  const takes = (bytes * 8) / ((limited ? limit : exampleSpeed) * 1e6)
  if (takes < longUpload) return null
  return (
    <Banner tone="warn" title={`The first upload is large: about ${size(bytes)}`}>
      Backups run one at a time, so every other plan waits while this one uploads. At{' '}
      {limited ? `your upload limit of ${limit} Mbit/s` : `${exampleSpeed} Mbit/s, an example speed`}, this takes about{' '}
      {duration(takes)}. A snapshot is only written when a backup ends, so if it takes longer than your{' '}
      {hours && `${hours}-hour `}missed-backup window, AWS may send its missed-backup alarm. That is expected here. To
      keep your small plans protected, run them first, then this one.
    </Banner>
  )
}

export const plansCrumb = { name: 'Plans', href: '/plans' }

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

export const NotFound = ({ what }: { what: 'plan' | 'run' }) => (
  <>
    <h1>No such {what}</h1>
    <p>Nothing was deleted. The address may be wrong.</p>
    <Actions>
      <Button href={`/${what}s`}>See all {what}s</Button>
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

const waiting = (running?: Run, skipsAt?: number | null) =>
  running && skipsAt
    ? `Waiting for the ${running.settings.name} backup to finish. If it can’t start by ${when(skipsAt * 1000)}, it is skipped until its next time.`
    : running
      ? `Waiting for the ${running.settings.name} backup to finish. It starts by itself, no need to press anything.`
      : 'It starts in a moment.'

/** The line under a plan in the list and on the overview. */
export function statusLine(plan: Plan, running?: Run) {
  const [run] = plan.runs
  const last = plan.lastSnapshotAt ? ` The last good backup ended ${when(plan.lastSnapshotAt * 1000)}.` : ''
  switch (planStatus(plan)) {
    case 'queued':
      return { text: waiting(running, plan.skipsAt) }
    case 'disabled':
      return {
        text: `Disabled. No new backups and no late alert until you enable it.${last || ' Nothing is stored for it yet.'}`,
        look: 'font-semibold text-warn',
      }
    case 'noBackupYet':
      return { text: `The first backup has not run. Run it now, or it starts ${whenThere(plan.nextRunAt!)}.` }
    case 'running':
      return { text: `Backing up now. Started ${when(run.startedAt * 1000)}.${last}` }
    case 'stalled':
      return {
        text: `The backup has made no progress since ${when(run.stalledSince! * 1000)}. Your stored backups are not affected. Other plans wait behind it. See the run.${last}`,
        look: 'font-semibold text-warn',
      }
    case 'succeeded':
      return {
        text: `Last backup succeeded ${when(run.startedAt * 1000)}, ${duration(run.endedAt! - run.startedAt)}, ${size(run.added)} added.`,
      }
    case 'succeededWithWarnings':
      return {
        text: `${run.problem!.title}${!run.dropped ? '. Everything else was backed up' : run.dropConfirmedAt ? ', which you confirmed' : '. Check that every disk is mounted'}. See the run.`,
        look: 'font-semibold text-warn',
      }
    case 'skipped':
      return {
        text: `${run.problem!.title}. It starts ${whenThere(plan.nextRunAt!)}, or run it now.${last}`,
        look: 'font-semibold text-warn',
      }
    case 'cancelled':
      return { text: `You cancelled the backup ${when(run.cancelledAt! * 1000)}.${last}` }
    default:
      return {
        text: `${run.problem!.title}. Your stored backups are not affected.${last} ${run.retryAt ? `Rusticle tries again ${when(run.retryAt * 1000)}.` : `${run.retry === maxRetries ? `All ${maxRetries} retries failed. ` : ''}Open the plan to see what to do.`}`,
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
                    <PlanChip plan={plan} now={now} />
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
                      onClick={() => start({ plan: plan.id })}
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
export const Fact = ({ name, value, note }: { name: string; value: string; note?: string }) => (
  <div class="border-t border-line py-3">
    <h3 class="type-overline text-muted">{name}</h3>
    <p class="type-title mt-1 font-mono font-normal">{value}</p>
    {note && <p class="type-caption mt-1 text-muted">{note}</p>}
  </div>
)

export function PlanPage({ id, live, now, onSessionEnd }: PageProps & { id: number; live?: ServiceState }) {
  const { data: plans, isError, dataUpdatedAt, refetch } = usePlans()
  const { start, starting, problem } = useRunNow(onSessionEnd)
  const enabled = useEnabled(onSessionEnd)
  const { data: sources } = useSources()
  const { data: docker } = useDocker()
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
  const ahead = live?.running[0] && timeLeft(live.running[0])
  const reason = busyReason(plan, running)
  const next = plan.queuedAt
    ? waiting(running, plan.skipsAt)
    : latest?.retryAt
      ? `${when(latest.retryAt * 1000)}, retry ${latest.retry + 1} of ${maxRetries}`
      : plan.nextRunAt && nextRun(plan.nextRunAt, now)
  const isOn = enabled.changing?.enabled ?? plan.enabled
  const folderMissing =
    latest?.result === 'failed' &&
    sources &&
    plan.folders.some((f) => !sources.folders.some((s) => `${f}/`.startsWith(`${s.path}/`)))
  const run = (
    <Button
      kind="primary"
      icon="run"
      busy={starting === id}
      disabledReason={reason}
      onClick={() => start({ plan: id })}
    >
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
      <Crumbs trail={[plansCrumb]} here={plan.name} />
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <h1 class="min-w-0 wrap-anywhere">{plan.name}</h1>
        <PlanChip plan={plan} now={now} />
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
      {plan.queuedAt && (
        <Banner
          tone="info"
          title={running ? `Waiting for the ${running.settings.name} backup` : 'Waiting for its turn'}
          actions={<LeaveQueue plan={id} onSessionEnd={onSessionEnd} />}
        >
          Backups run one at a time. This one starts by itself
          {running && live?.queued[0] === id
            ? ` when the ${running.settings.name} backup ends${ahead ? `. ${ahead}` : ''}`
            : ' when it is its turn'}
          .
          {plan.skipsAt &&
            ` If that is after ${when(plan.skipsAt * 1000)}, it is skipped until its next time, because it stops containers. Run it now to let it wait.`}
        </Banner>
      )}
      <LargeFirstUpload bytes={firstUpload} />
      {latest ? (
        <>
          {plan.drop && plan.drop !== latest.id && (
            <Banner
              tone="warn"
              title="An earlier backup had a large drop in files"
              actions={<Button href={`/runs/${plan.drop}`}>See the backup with the drop</Button>}
            >
              Retention removes none of the plan’s snapshots until you confirm the drop or a later backup has the files.
            </Banner>
          )}
          <RunProblem
            run={latest}
            plan={plan}
            actions={
              folderMissing ? (
                <Button expanded={helpOpen} onClick={() => setHelpOpen(!helpOpen)}>
                  Show how to mount a folder
                </Button>
              ) : (
                (latest.foundEmpty || plan.drop === latest.id) && (
                  <MissingFiles
                    run={latest}
                    plan={plan}
                    disabledReason={reason}
                    onAllowEmpty={() => start({ plan: id, allowEmpty: true })}
                    onSessionEnd={onSessionEnd}
                  />
                )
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
                      <StatusChip status={runStatus(latest)} detail={stalledFor(now, latest)} />
                      {latest.endedAt && !neverStarted(latest) && `in ${duration(latest.endedAt - latest.startedAt)}`}
                    </span>,
                  ],
                  ...(neverStarted(latest) ? [] : ([['Started', startOf(latest)]] as [string, string][])),
                  ...(latest.snapshot
                    ? ([
                        ['Added', size(latest.added)],
                        ['Snapshot', `${latest.snapshot.slice(0, 8)}, ${count(latest.changed, 'file')} new or changed`],
                      ] as [string, string][])
                    : []),
                  ...(!latest.snapshot && plan.lastSnapshotAt
                    ? ([['Last good backup', when(plan.lastSnapshotAt * 1000)]] as [string, string][])
                    : []),
                  ...(plan.queuedAt || plan.nextRunAt ? ([['Next backup', next]] as [string, string][]) : []),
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
            {plan.queuedAt
              ? waiting(running, plan.skipsAt)
              : `The first backup starts ${whenThere(plan.nextRunAt!)}, or run it now.`}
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
                'Stop containers',
                <>
                  {plan.containers.length ? folders(plan.containers) : 'None'}
                  {plan.containers.length > 0 && (
                    <span class="type-caption mt-1 block text-muted">
                      Stopped for at most {count(plan.stopHours, 'hour')}.{' '}
                      {plan.runLate
                        ? 'If another backup is running at its time, it waits and runs late.'
                        : 'If another backup is running at its time, it skips to its next time.'}
                    </span>
                  )}
                  {docker === null && (
                    <span class="type-caption mt-1 block text-muted">
                      {plan.containers.length
                        ? 'Docker access is off, so the backups of this plan fail. Turn it on in Settings, or edit the plan.'
                        : 'Docker access is off, so no containers are stopped.'}
                    </span>
                  )}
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
                  <StatusChip status={runStatus(r)} detail={stalledFor(now, r)} />
                </td>
                <td class="type-data">{r.endedAt && !neverStarted(r) ? duration(r.endedAt - r.startedAt) : '–'}</td>
                <td class="type-data">{r.snapshot ? size(r.added) : '–'}</td>
              </Row>
            ))}
          </Table>
        </Section>
      )}
    </Columns>
  )
}

/** A run and the retries it belongs to, first to last. runs are its plan's, newest first. */
function triesOf(run: Run, runs: Run[]) {
  let last = runs.findIndex((r) => r.id === run.id)
  if (last < 0) return [run] // too old to be in the list
  let first = last
  while (runs[first].retry && runs[first + 1]) first++
  while (runs[last - 1]?.retry) last--
  return runs.slice(last, first + 1).reverse()
}

/** Leads to another run of the same plan. */
const RunLink = ({ run }: { run: Run }) => (
  <a class="flex min-h-touch flex-wrap items-center gap-x-2" href={`/runs/${run.id}`}>
    <span class="underline underline-offset-4">{when(run.startedAt * 1000)}</span>
    <StatusChip status={runStatus(run)} />
  </a>
)

export function RunPage({ id, live, now, onSessionEnd }: PageProps & { id: number; live?: ServiceState }) {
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
  const tries = triesOf(run, plan?.runs ?? [])
  // After an interruption, the service runs the plan again.
  const later = result === 'interrupted' ? plan?.runs.filter((r) => r.id > id && r.endedAt) : undefined
  const recovered = later?.findLast((r) => r.snapshot)
  const again = recovered ?? later?.at(-1)
  const isRunning = result === 'running'
  const status = runStatus(run)
  const active = isRunning ? live?.running.find((r) => r.id === id) : undefined
  const percent = active && percentOf(active)
  const next = plan?.nextRunAt && nextRun(plan.nextRunAt, now)
  const step = run.snapshot ? runSteps.length : isRunning ? active?.progress.step : run.step
  const cancel = isRunning && (
    <CancelRun
      run={id}
      cancelling={!!run.cancelledAt || active?.cancelled}
      next={next ? `The plan runs again ${next}.` : undefined}
      onSessionEnd={onSessionEnd}
    />
  )
  const stopped = containersNote(run)
  const behind = plans?.filter((p) => p.queuedAt).map((p) => p.name)
  return (
    <Columns
      aside={
        (run.snapshot || next || stopped) && (
          <aside class="flex flex-col gap-3" aria-labelledby="result">
            <h2 id="result" class="type-overline text-muted">
              {run.snapshot ? 'Result' : 'Plan'}
            </h2>
            {run.snapshot && (
              <div class="border-t border-line pt-3">
                <h3 class="type-overline text-muted">What it did</h3>
                <p class="mt-1 wrap-anywhere">
                  Added one snapshot to {settings.name}. Rusticle found it in the repository afterwards.
                </p>
              </div>
            )}
            {next && (
              <div class="border-t border-line pt-3">
                <h3 class="type-overline text-muted">Next</h3>
                <p class="mt-1">{next}</p>
              </div>
            )}
            {stopped && (
              <div class="border-t border-line pt-3">
                <h3 class="type-overline text-muted">Containers</h3>
                <p class="mt-1">{stopped}</p>
              </div>
            )}
          </aside>
        )
      }
    >
      <Crumbs trail={[{ name: 'Runs', href: '/runs' }]} here={`Backup · ${started}`} />
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <h1 class="min-w-0 wrap-anywhere">{settings.name}</h1>
        <span role="status">
          <StatusChip status={status} detail={stalledFor(now, run)} />
        </span>
      </div>
      <div class="flex flex-wrap gap-2">
        <MetaChip>
          <StorageClassName of={classOf[settings.storageClass]} />
        </MetaChip>
        {run.retry > 0 && (
          <MetaChip>
            Retry {run.retry} of {maxRetries}
          </MetaChip>
        )}
      </div>
      {isError && <NotRead title="Could not load the run" readAt={dataUpdatedAt} onRetry={refetch} />}
      {problem}
      <ContainersDown {...run} />
      {run.stalledSince && (
        <Banner
          tone="warn"
          title={`No progress for ${now ? duration(Date.parse(now) / 1000 - run.stalledSince) : 'over an hour'}`}
          actions={cancel}
        >
          The run is still open, but it has made no progress since {when(run.stalledSince * 1000)}. Other plans wait
          behind it. Rusticle doesn’t stop it, and your stored backups are not affected. Check that the plan’s folders
          can be opened and that this NAS reaches AWS. If the run doesn’t go on, cancel it. What it uploaded is kept.
          {run.cancelledAt && ' If it doesn’t stop either, restart the container.'}
        </Banner>
      )}
      {recovered && (
        <Banner tone="info" title="The container stopped, and Rusticle caught up">
          The container was stopped or restarted during this backup. Rusticle has backed up the plan since, so there is
          nothing to do.
        </Banner>
      )}
      <RunProblem
        run={recovered ? { ...run, problem: null } : run}
        plan={plan}
        actions={
          (unreadFiles.length > 0 || !run.snapshot || plan?.drop === id) && (
            <>
              {unreadFiles.length > 0 && (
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
              )}
              {(!run.snapshot || plan?.drop === id) && (
                <>
                  <Button kind="primary" href={`/plans/${run.plan}`}>
                    Open plan
                  </Button>
                  <Button
                    busy={starting !== undefined}
                    disabledReason={plan && busyReason(plan, runningRun(plans!))}
                    onClick={() => start({ plan: run.plan })}
                  >
                    Run plan now
                  </Button>
                </>
              )}
              <MissingFiles
                run={run}
                plan={plan}
                disabledReason={plan && busyReason(plan, runningRun(plans!))}
                onAllowEmpty={() => start({ plan: run.plan, allowEmpty: true })}
                onSessionEnd={onSessionEnd}
              />
            </>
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
        {step !== undefined && step !== null && (
          <div class="mb-3 flex flex-col gap-3">
            <Stepper
              label="Backup steps"
              steps={runSteps}
              current={step}
              ended={result === 'failed' || result === 'cancelled' ? result : undefined}
            />
            {isRunning && !run.stalledSince && (
              <Progress
                label={active?.cancelled ? 'Cancelling' : 'Backing up'}
                percent={percent}
                end={now && duration(Date.parse(now) / 1000 - startedAt)}
                note={`${
                  percent === undefined
                    ? 'The total is not known until the scan ends, so there is no percentage and no finish time.'
                    : `${timeLeft(active!) ?? 'The time left shows once the speed is steady'}.`
                } The page updates by itself. You can close it, and the backup goes on.`}
              />
            )}
            {run.snapshot && <div class="h-2.5 rounded-control bg-ok" aria-hidden="true" />}
          </div>
        )}
        <Details
          rows={[
            [status === 'skipped' ? 'Skipped' : neverStarted(run) ? 'Cancelled' : 'Started', startOf(run)],
            ...(active
              ? ([
                  ['Elapsed', now ? duration(Date.parse(now) / 1000 - startedAt) : '–'],
                  [
                    'Read or unchanged',
                    `${size(active.progress.done)}${active.progress.total === null ? ' so far' : ` of ${size(active.progress.total)}`}`,
                  ],
                  ['Uploaded', `${size(active.progress.uploaded)} so far`],
                ] as [string, string][])
              : []),
            ...(endedAt && !neverStarted(run)
              ? ([
                  [
                    result === 'cancelled' ? 'Cancelled' : 'Finished',
                    `${when(endedAt * 1000)}, took ${duration(endedAt - startedAt)}`,
                  ],
                ] as [string, string][])
              : []),
            ...(run.stalledSince
              ? ([
                  ['Last progress', when(run.stalledSince * 1000)],
                  ['Waiting behind it', behind?.join(', ') || 'No plan'],
                ] as [string, string][])
              : []),
            ...(tries.length > 1 || run.retryAt
              ? ([
                  [
                    'Tries',
                    <>
                      {tries.map((r) =>
                        r.id === id ? (
                          <span key={r.id} class="flex min-h-touch items-center">
                            {started}, this run
                          </span>
                        ) : (
                          <RunLink key={r.id} run={r} />
                        ),
                      )}
                      {run.retryAt &&
                        `Next: ${when(run.retryAt * 1000)}, retry ${run.retry + 1} of ${maxRetries}. An alert is sent if none works.`}
                    </>,
                  ],
                ] as [string, ComponentChildren][])
              : []),
            ...(again
              ? ([[recovered ? 'Caught up' : 'Ran again', <RunLink key="again" run={again} />]] as [
                  string,
                  ComponentChildren,
                ][])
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
              : endedAt && !neverStarted(run)
                ? ([['Uploaded', size(run.added)]] as [string, string][])
                : []),
          ]}
        />
        <div class="mt-3 flex flex-wrap items-start gap-3 border-t border-line pt-4">
          <Button href="/runs">Back to Runs</Button>
          {(!run.problem || run.snapshot || recovered) && <Button href={`/plans/${run.plan}`}>Open plan</Button>}
          {!run.stalledSince && cancel}
        </div>
      </Panel>
      {!neverStarted(run) && <RunLog run={id} lines={active?.progress.lines} output={run.output} />}
    </Columns>
  )
}
