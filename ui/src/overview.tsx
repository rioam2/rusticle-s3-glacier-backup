import type { ComponentChildren } from 'preact'
import { Actions, Button } from './controls'
import { EmptyState, LedgerEntry, Progress } from './data'
import { Banner } from './feedback'
import { count, hours, timeLeft, when } from './format'
import { percentOf, type ServiceState } from './live'
import { classOf, planStatus, runningRun, type Plan } from './plan-data'
import {
  Columns,
  Fact,
  lateFor,
  NotRead,
  Section,
  stalledFor,
  statusLine,
  useEnabled,
  useRunNow,
  type PageProps,
} from './plans'
import { useConnection, usePlans, useRefreshAWS, type Connection } from './queries'
import { nextRun, scheduleName } from './schedule'
import { MetaChip, StatusChip, StorageClassName } from './status'

const broken = ['late', 'failed', 'interrupted', 'stalled']
const names = (plans: Plan[]) => new Intl.ListFormat('en').format(plans.map((p) => p.name))
const be = (plans: Plan[]) => (plans.length === 1 ? 'is' : 'are')
const Good = () => <span class="text-ok">.</span>
const Bad = ({ children }: { children: ComponentChildren }) => <span class="text-danger">{children}</span>

/** The page's first two lines. They name every plan that isn't fine, so that a healthy one never hides it. */
function verdict(plans: Plan[], concerns: number, now: string): { title: ComponentChildren; lead: string } {
  const of = (...health: string[]) => plans.filter((p) => health.includes(p.health))
  const bad = of(...broken)
  const none = of('noBackupYet')
  const outdated = of('waiting')
  const warned = of('onTimeWithWarnings')
  const disabled = of('disabled')
  const healthy = of('healthy')
  const rest = [
    none.length && `${names(none)} ${none.length === 1 ? 'has' : 'have'} no backup yet.`,
    outdated.length && `${names(outdated)} ${outdated.length === 1 ? 'waits' : 'wait'} for a newer backup.`,
    warned.length && `${names(warned)} finished with warnings.`,
    disabled.length && `${names(disabled)} ${be(disabled)} disabled and not protecting new changes.`,
    healthy.length && `${names(healthy)} ${be(healthy)} on time.`,
  ].filter(Boolean)
  const lead = (...first: string[]) => [...first, ...rest].join(' ')
  if (bad.length === 1) {
    const [plan] = bad
    const safe = plan.lastBackupAt ? 'Your stored backups are not affected.' : 'Nothing is stored for it yet.'
    const late = lateFor(plan, now)
    const title =
      plan.health === 'late' ? (
        late ? (
          <>
            {plan.name} has not been backed up for <Bad>{late}</Bad>.
          </>
        ) : (
          <>
            {plan.name} has <Bad>never</Bad> been backed up.
          </>
        )
      ) : plan.health === 'stalled' ? (
        <>
          The {plan.name} backup makes <Bad>no progress</Bad>.
        </>
      ) : (
        <>
          The latest {plan.name} backup <Bad>{plan.health === 'failed' ? 'failed' : 'was interrupted'}</Bad>.
        </>
      )
    return { title, lead: lead(safe) }
  }
  if (bad.length) {
    const what = [
      [of('late'), 'late'],
      [of('failed'), 'failed'],
      [of('interrupted'), 'interrupted'],
      [of('stalled'), 'without progress'],
    ] as const
    const list = what.filter(([p]) => p.length).map(([p, word]) => `${names(p)} (${word})`)
    return {
      title: (
        <>
          <Bad>{bad.length}</Bad> of {count(plans.length, 'plan')} need attention.
        </>
      ),
      lead: lead(`${new Intl.ListFormat('en').format(list)}. Your stored backups are not affected.`),
    }
  }
  if (disabled.length === plans.length) return { title: 'No plan is enabled.', lead: lead() }
  if (none.length || outdated.length) return { title: 'Not everything is backed up yet.', lead: lead() }
  if (concerns)
    return {
      title: (
        <>
          Backed up, but <Bad>{count(concerns, 'thing')}</Bad> {concerns === 1 ? 'needs' : 'need'} attention.
        </>
      ),
      lead: lead(),
    }
  if (warned.length)
    return {
      title: (
        <>
          Backed up, with <span class="text-warn">warnings</span>.
        </>
      ),
      lead: lead(),
    }
  return {
    title: (
      <>
        {disabled.length ? 'Every enabled plan is backed up' : 'Everything is backed up'}
        <Good />
      </>
    ),
    lead: lead(),
  }
}

export function Overview({ live, lost, now, onSessionEnd }: PageProps & { live?: ServiceState; lost: boolean }) {
  const { data: plans, isError, dataUpdatedAt, refetch } = usePlans()
  const connection = useConnection()
  const refresh = useRefreshAWS(onSessionEnd)
  const enabled = useEnabled(onSessionEnd)
  const runNow = useRunNow(onSessionEnd)
  const aws = awsState(connection.data)
  const unhealthy = live?.status === 'unhealthy'
  // Without a plan of its own, the page has to say it.
  const concerns = live?.attention.filter((a) => !a.plan) ?? []
  const running = plans && runningRun(plans)
  const bad = plans?.filter((p) => broken.includes(p.health)) ?? []
  // An unknown state must never look healthy.
  const known = plans && live && now && !isError && !lost && !unhealthy
  const said = known && plans.length > 0 && verdict(plans, concerns.length, now)
  const onRefresh = () => refresh.mutate()
  return (
    <Columns
      aside={
        <aside aria-labelledby="protection">
          <h2 id="protection" class="type-overline mb-3 text-muted">
            Protection
          </h2>
          <Backstop aws={aws} refreshing={refresh.isPending} onRefresh={onRefresh} />
          <SettingsCopy copy={live?.settingsCopy} />
        </aside>
      }
    >
      <div>
        {now && <p class="type-overline mb-2 text-muted">{when(now)}</p>}
        <h1 class="wrap-anywhere">
          {said
            ? said.title
            : known
              ? 'Nothing is backed up yet'
              : unhealthy
                ? 'Rusticle can’t back up now.'
                : 'Overview'}
        </h1>
        {said && <p class="type-lead mt-2 wrap-anywhere text-muted">{said.lead}</p>}
      </div>
      {unhealthy && (
        <Banner tone="danger" title="Rusticle is unhealthy" takeFocus>
          {live.error}. Your stored backups are not affected. Check the container log.
        </Banner>
      )}
      {isError && <NotRead title="Could not load plans" readAt={dataUpdatedAt} onRetry={refetch} />}
      {!known && !isError && !lost && !unhealthy && (
        <p role="status">Reading the plans… No verdict is shown until it is known.</p>
      )}
      {said && (
        <div class="max-desktop:[&_a]:w-full">
          <Actions>
            {bad.length ? (
              <>
                {bad.length === 1 && (
                  <Button kind="primary" href={`/plans/${bad[0].id}`}>
                    Open the {bad[0].name} plan
                  </Button>
                )}
                {bad.length === 1 && bad[0].runs[0] && (
                  <Button href={`/runs/${bad[0].runs[0].id}`}>See the latest run</Button>
                )}
                {bad.length > 1 && (
                  <Button kind="primary" href="/plans">
                    See all plans
                  </Button>
                )}
              </>
            ) : (
              <Button icon="run" href="/plans">
                Run a plan now
              </Button>
            )}
          </Actions>
        </div>
      )}
      {concerns.map(({ title, text }) => (
        <Banner key={title} tone="warn" title={title}>
          {text}
        </Banner>
      ))}
      {refresh.isError && (
        <Banner tone="danger" title="Rusticle did not answer" takeFocus>
          The values from AWS were not refreshed. Your stored backups are not affected. Try again in a moment.
        </Banner>
      )}
      {aws?.failed && (
        <Banner
          tone="warn"
          title="The values from AWS could not be read"
          actions={
            <Button icon="refresh" busy={refresh.isPending} onClick={onRefresh}>
              Try again
            </Button>
          }
        >
          {aws.readAt ? `Showing the last values, from ${when(aws.readAt)}. ` : 'They were never read. '}
          Backups are not affected by this. Rusticle tries again by itself every 15 minutes. If this stays, test the
          connection in Settings.
        </Banner>
      )}
      {runNow.problem}
      {enabled.problem}
      {plans?.length === 0 && (
        <EmptyState
          icon="folder"
          title="No plans yet"
          action={
            <Button kind="primary" icon="folder" href="/plans/new">
              Create a plan
            </Button>
          }
        >
          Rusticle is connected to AWS. To protect your data, create a plan: pick the folders, choose a storage class,
          with its cost shown first, then run it now or let the schedule do it.
        </EmptyState>
      )}
      {!!plans?.length && (
        <Section title="Plans">
          <div>
            {plans.map((plan) => (
              <PlanEntry
                key={plan.id}
                plan={plan}
                plans={plans}
                live={live}
                now={now}
                action={
                  plan.health === 'disabled' ? (
                    <Button
                      icon="play"
                      busy={enabled.changing?.plan === plan.id}
                      onClick={() => enabled.set({ plan: plan.id, enabled: true })}
                    >
                      Enable plan
                    </Button>
                  ) : plan.health === 'noBackupYet' && !plan.queuedAt && running?.plan !== plan.id ? (
                    <Button
                      icon="run"
                      busy={runNow.starting === plan.id}
                      onClick={() => runNow.start({ plan: plan.id })}
                    >
                      Run now
                    </Button>
                  ) : plan.health === 'onTimeWithWarnings' ? (
                    <Button href={`/runs/${plan.runs[0].id}`}>See the run</Button>
                  ) : undefined
                }
              />
            ))}
          </div>
        </Section>
      )}
    </Columns>
  )
}

function PlanEntry({
  plan,
  plans,
  live,
  now,
  action,
}: {
  plan: Plan
  plans: Plan[]
  live?: ServiceState
  now?: string
  action?: ComponentChildren
}) {
  const running = runningRun(plans)
  const [run] = plan.runs
  const current = live?.running.find((r) => r.id === run?.id)
  const ahead = plan.queuedAt && live?.queued[0] === plan.id && live.running[0] && timeLeft(live.running[0])
  const { text } = statusLine(plan, running)
  const isBad = broken.includes(plan.health)
  const detail = plan.health === 'late' ? now && lateFor(plan, now) : stalledFor(now, run)
  // Waiting hides no problem, because one keeps its own chip.
  const waits = plan.queuedAt && running && running.plan !== plan.id && !isBad
  const [label, time] = plan.queuedAt
    ? ['Queued', when(plan.queuedAt * 1000)]
    : run
      ? [planStatus(plan) === 'running' ? 'Running since' : 'Last run', when(run.startedAt * 1000)]
      : ['No run yet', '']
  return (
    <LedgerEntry
      margin={
        <>
          {label} <br class="max-desktop:hidden" />
          {time}
        </>
      }
      title={
        <a
          class="inline-flex min-h-touch items-center wrap-anywhere underline underline-offset-4"
          href={`/plans/${plan.id}`}
        >
          {plan.name}
        </a>
      }
      status={
        waits ? (
          <StatusChip status="waiting" detail={`${running.settings.name} backup`} />
        ) : (
          <StatusChip status={plan.health} detail={detail || undefined} />
        )
      }
      meta={
        <span class="flex flex-wrap gap-2.5 max-desktop:hidden">
          <MetaChip>
            <StorageClassName of={classOf[plan.storageClass]} size={15} />
          </MetaChip>
          <MetaChip>{scheduleName(plan.schedule)}</MetaChip>
        </span>
      }
      action={
        <>
          {current && !current.stalled && percentOf(current) !== undefined && (
            <Progress label={`${plan.name} backup`} percent={percentOf(current)!} />
          )}
          {action}
        </>
      }
    >
      {!plan.lastSnapshotAt && running?.plan === plan.id && 'Not protected until the first backup finishes. '}
      {isBad ? <strong>{text}</strong> : text}
      {ahead && ` ${ahead}.`}
      {plan.nextRunAt && !plan.queuedAt && !run?.retryAt && run && ` Next backup ${nextRun(plan.nextRunAt, now)}.`}
    </LedgerEntry>
  )
}

type AWS = {
  on?: boolean
  firing?: boolean
  confirmed?: boolean
  window?: number
  /** When the oldest of the values was read. */
  readAt?: string
  failed: boolean
}

/** What AWS last said about its alarm. Undefined before the page knows. */
function awsState(connection?: Connection): AWS | undefined {
  if (!connection) return
  const { missedBackupAlarm: alarm, alertAddresses: addresses, missedBackupHours: window } = connection.limits
  const all = [alarm, addresses, window]
  return {
    on: alarm?.values ? alarm.values[0] === 1 : undefined,
    firing: alarm?.values?.[1] === 1,
    confirmed: addresses?.values ? addresses.values[0] > 0 && !addresses.values[1] : undefined,
    window: window?.values?.[0],
    readAt: all
      .flatMap((l) => l?.readAt ?? [])
      .sort()
      .at(0),
    failed: all.some((l) => l?.failed),
  }
}

function Backstop({ aws, refreshing, onRefresh }: { aws?: AWS; refreshing: boolean; onRefresh: () => void }) {
  const status = refreshing ? 'refreshing' : !aws?.readAt ? 'unavailable' : aws.failed ? 'stale' : 'current'
  return (
    <>
      <Fact
        name="Missed-backup alarm on AWS"
        value={aws?.on === undefined ? 'Unknown' : !aws.on ? 'Off' : aws.firing ? 'On, firing' : 'On'}
        note={`${aws?.window ? `${aws.on ? 'Fires' : 'Once it is on, it fires'} after ${hours(aws.window)} without a new snapshot from any plan. ` : ''}It does not notice when only one plan stops. Rusticle’s own late alerts do.`}
      />
      <Fact
        name="Address for AWS alerts"
        value={aws?.confirmed === undefined ? 'Unknown' : aws.confirmed ? 'Confirmed' : 'Not confirmed'}
      />
      <div class="flex flex-col items-start gap-2 border-t border-line py-3">
        <h3 class="type-overline text-muted">Freshness</h3>
        <p role="status">
          <StatusChip status={status} detail={status === 'stale' ? `from ${when(aws!.readAt!)}` : undefined} />
        </p>
        <p class="type-caption text-muted">
          {aws?.readAt && `Read from AWS ${when(aws.readAt)}. `}Rusticle reads these values once a day.
        </p>
        <Button icon="refresh" busy={refreshing} onClick={onRefresh}>
          Refresh from AWS
        </Button>
      </div>
    </>
  )
}

const copyStates = {
  saved: ['copySaved', ''],
  behind: ['copyBehind', 'Your latest changes are not in it yet. Rusticle is saving them now.'],
  failed: ['copyFailed', 'Your latest changes are not in it.'],
} as const

/** When the last good copy was saved. What keeps a newer one from being saved is among the concerns. */
function SettingsCopy({ copy }: { copy: ServiceState['settingsCopy'] }) {
  const [status, note] = copy ? copyStates[copy.status] : (['unavailable', ''] as const)
  return (
    <div class="flex flex-col items-start gap-2 border-t border-line py-3">
      <h3 class="type-overline text-muted">Settings copy</h3>
      <p role="status">
        <StatusChip status={status} />
      </p>
      {copy && <p>{copy.savedAt ? `Last saved ${when(copy.savedAt * 1000)}. ${note}` : 'Nothing is saved yet.'}</p>}
      <p class="type-caption text-muted">
        Rusticle keeps an encrypted copy of your plans and settings on AWS, so that they are not lost with this NAS.
      </p>
    </div>
  )
}
