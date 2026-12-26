import { useMutation, useQuery, useQueryClient } from '@tanstack/preact-query'
import type { ComponentChildren } from 'preact'
import { Actions, Button } from './controls'
import { Details, EmptyState, Panel, Progress, Row, Table } from './data'
import { Banner } from './feedback'
import { count, duration, saveFile, size, when } from './format'
import { NoAnswer } from './sign-in'
import { MetaChip, StatusChip, storageClasses, StorageClassName, type Status, type StorageClass } from './status'

export type PlanSettings = { name: string; folders: string[]; exclusions: string[]; storageClass: string }
/** One backup. Times are in Unix seconds. */
export type Run = {
  id: number
  plan: number
  /** The plan's when the run started. */
  settings: PlanSettings
  startedAt: number
  /** Also null if Rusticle stopped during the run. */
  endedAt: number | null
  result: Extract<Status, 'running' | 'succeeded' | 'succeededWithWarnings' | 'failed' | 'interrupted'>
  problem: { title: string; text: string } | null
  snapshot: string
  files: number
  changed: number
  added: number
  unread: number
  output: string
  unreadFiles?: { path: string; reason: string }[]
}
/** runs holds the latest ones, newest first. */
export type Plan = PlanSettings & { id: number; lastSnapshotAt: number | null; runs: Run[] }
export type PageProps = { onSessionEnd: () => void }

export const classOf: Record<string, StorageClass> = {
  GLACIER_IR: 'instant',
  GLACIER: 'flexible',
  DEEP_ARCHIVE: 'deep',
}

// Prices are from docs/research/rustic-behavior.md, for a GB, rounded to the cent for a TB.
export const classFacts: Record<StorageClass, [string, string][]> = {
  instant: [
    ['Storage', 'About $4.00 per TB per month'],
    ['Restore wait', 'None. Restores start at once'],
    ['Minimum charge', '90 days'],
    ['Suits', 'Appdata you may need today'],
  ],
  flexible: [
    ['Storage', 'About $3.60 per TB per month'],
    ['Restore wait', 'Hours, typically 3 to 12'],
    ['Minimum charge', '90 days'],
    ['Suits', 'Documents, rarely read'],
  ],
  deep: [
    ['Storage', 'About $0.99 per TB per month'],
    ['Restore wait', 'Up to about 2 days'],
    ['Minimum charge', '180 days'],
    ['Suits', 'Photos and old archives'],
  ],
}

const tones = { failed: 'danger', interrupted: 'warn', succeededWithWarnings: 'warn' } as const
/** What went wrong in a run, if anything did. */
export function RunProblem({ run, actions }: { run: Run; actions?: ComponentChildren }) {
  if (!run.problem) return null
  return (
    <Banner tone={tones[run.result as keyof typeof tones]} title={run.problem.title} actions={actions}>
      {run.problem.text}
    </Banner>
  )
}

export async function read<T>(path: string): Promise<T | null> {
  const res = await fetch(path, { signal: AbortSignal.timeout(10_000) })
  if (res.status === 404) return null
  if (!res.ok) throw new Error(`${path}: ${res.status}`)
  return res.json()
}

export const plansKey = ['runs', 'plans']
export const usePlans = () =>
  useQuery({ queryKey: plansKey, queryFn: () => read<{ plans: Plan[] }>('/api/plans').then((a) => a!.plans) })

/** Starts a run and opens its page. */
export function useStartRun(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  const { mutate, data, isError, isPending, variables } = useMutation({
    mutationFn: async (plan: number) => {
      const res = await fetch(`/api/plans/${plan}/runs`, { method: 'POST', signal: AbortSignal.timeout(10_000) })
      if (res.status === 401) onSessionEnd()
      else if (res.status === 201) location.href = `/runs/${(await res.json()).id}`
      else if (res.status === 409) return { refused: (await res.json()).error as string }
      else throw new Error(`start a run: ${res.status}`)
      return {}
    },
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ['runs'] })
    },
  })
  return {
    start: mutate,
    starting: isPending ? variables : undefined,
    problem: isError ? (
      <NoAnswer />
    ) : (
      data?.refused && (
        <Banner tone="info" title="The backup did not start" takeFocus>
          {data.refused} Run the plan again when it has ended.
        </Banner>
      )
    ),
  }
}

/** A run that is still open. The service allows one. */
export const openRun = (plans: Plan[]) => plans.map((p) => p.runs[0]).find((r) => r?.result === 'running')

/** Why a plan can't be started now. */
export const busyReason = (plan: number, open?: Run) =>
  open &&
  (open.plan === plan ? 'Already running.' : `The ${open.settings.name} backup is running. Backups run one at a time.`)

export const PlanStatus = ({ plan }: { plan: Plan }) => <StatusChip status={plan.runs[0]?.result ?? 'noBackupYet'} />

export function Crumbs({ children }: { children: ComponentChildren }) {
  return (
    <nav aria-label="Breadcrumb" class="-mb-2 flex flex-wrap items-center gap-x-2">
      <a class="inline-flex min-h-touch items-center text-muted underline underline-offset-3" href="/plans">
        Plans
      </a>
      <span class="text-muted" aria-hidden="true">
        /
      </span>
      {children}
    </nav>
  )
}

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

export const NotRead = ({ title, onRetry }: { title: string; onRetry: () => void }) => (
  <Banner
    tone="danger"
    title={title}
    takeFocus
    actions={
      <Button kind="primary" icon="refresh" onClick={onRetry}>
        Try again
      </Button>
    }
  >
    Rusticle did not answer. Your plans and stored backups are not affected. Try again in a moment.
  </Banner>
)

function lastResult(plan: Plan) {
  const [run] = plan.runs
  if (!run) return { text: 'The first backup has not run. Run it now.' }
  const last = plan.lastSnapshotAt ? ` The last good backup ended ${when(plan.lastSnapshotAt * 1000)}.` : ''
  switch (run.result) {
    case 'running':
      return { text: `Backing up now. Started ${when(run.startedAt * 1000)}.${last}` }
    case 'succeeded':
      return {
        text: `Last backup succeeded ${when(run.startedAt * 1000)}, ${duration(run.endedAt! - run.startedAt)}, ${size(run.added)} added.`,
      }
    case 'succeededWithWarnings':
      return { text: `${run.problem!.title}. See the run for the names.`, look: 'font-semibold text-warn' }
    default:
      return {
        text: `${run.problem!.title}. Your stored backups are not affected.${last}`,
        look: `font-semibold ${run.result === 'failed' ? 'text-danger' : 'text-warn'}`,
      }
  }
}

export function Plans({ onSessionEnd }: PageProps) {
  const { data: plans, isError, refetch } = usePlans()
  const { start, starting, problem } = useStartRun(onSessionEnd)
  const create = (
    <Button kind="primary" icon="folder" href="/plans/new">
      Create a plan
    </Button>
  )
  const open = plans && openRun(plans)
  return (
    <>
      <div class="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1>Plans</h1>
          {!!plans?.length && (
            <p class="type-lead mt-2 text-muted">
              Each plan has its own folders and exclusions. {count(plans.length, 'plan')}.
            </p>
          )}
        </div>
        {!!plans?.length && create}
      </div>
      {isError && <NotRead title="Could not load plans" onRetry={refetch} />}
      {problem}
      {!plans && !isError && <p role="status">Reading the plans…</p>}
      {plans?.length === 0 && (
        <EmptyState icon="folder" title="No plans yet" action={create}>
          A plan chooses folders and a storage class. Until one exists, nothing is backed up.
        </EmptyState>
      )}
      {!!plans?.length && (
        <ul class="border-line desktop:rounded-control desktop:border desktop:bg-surface">
          {plans.map((plan) => {
            const { text, look = 'text-muted' } = lastResult(plan)
            const reason = busyReason(plan.id, open)
            return (
              <li
                key={plan.id}
                class="grid gap-x-8 gap-y-3 border-line py-5 max-desktop:border-t desktop:grid-cols-[minmax(0,1fr)_170px_170px] desktop:px-4 desktop:not-first:border-t"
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
                    <PlanStatus plan={plan} />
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
                <div class="flex flex-col gap-1 [&_button]:w-full">
                  <Button
                    icon="run"
                    kind={plan.runs.length ? 'secondary' : 'primary'}
                    busy={starting === plan.id}
                    disabledReason={reason}
                    onClick={() => start(plan.id)}
                  >
                    Run now
                  </Button>
                  {open?.plan === plan.id && (
                    <Button kind="link" href={`/runs/${open.id}`}>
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
const Section = ({ title, note, children }: { title: string; note?: string; children: ComponentChildren }) => (
  <section class="mt-2 flex flex-col gap-3 border-t border-line pt-5">
    <h2>{title}</h2>
    {note && <p class="text-muted">{note}</p>}
    {children}
  </section>
)
const Fact = ({ name, value, note }: { name: string; value: string; note?: string }) => (
  <div class="border-t border-line py-3">
    <h3 class="type-overline text-muted">{name}</h3>
    <p class="type-title mt-1 font-mono font-normal">{value}</p>
    {note && <p class="type-caption mt-1 text-muted">{note}</p>}
  </div>
)

export function PlanPage({ id, onSessionEnd }: PageProps & { id: number }) {
  const { data: plans, isError, refetch } = usePlans()
  const { start, starting, problem } = useStartRun(onSessionEnd)
  const plan = plans?.find((p) => p.id === id)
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
  const reason = busyReason(id, openRun(plans!))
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
      <Crumbs>
        <span class="wrap-anywhere">{plan.name}</span>
      </Crumbs>
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <h1 class="min-w-0 wrap-anywhere">{plan.name}</h1>
        <PlanStatus plan={plan} />
      </div>
      <p class="type-lead wrap-anywhere text-muted">
        Backs up {plan.folders.join(', ')} to {storageClasses[storageClass].name}.
      </p>
      {isError && <NotRead title="Could not load the plan" onRetry={refetch} />}
      {problem}
      <Actions>
        {run}
        <Button href={`/plans/${id}/edit`}>Edit plan</Button>
      </Actions>
      {latest ? (
        <>
          <RunProblem run={latest} />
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
                  ['Started', when(latest.startedAt * 1000)],
                  ...(latest.snapshot
                    ? ([
                        ['Added', size(latest.added)],
                        ['Snapshot', `${latest.snapshot.slice(0, 8)}, ${count(latest.changed, 'file')} new or changed`],
                      ] as [string, string][])
                    : []),
                  ...(!latest.snapshot && plan.lastSnapshotAt
                    ? ([['Last good backup', when(plan.lastSnapshotAt * 1000)]] as [string, string][])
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
        <Banner tone="info" title="No backup has run yet">
          Nothing is stored for this plan, so there is nothing to restore. Run it now to make the first backup.
        </Banner>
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
          <Table label="Recent runs" columns={['Started', 'Took', 'Result', 'Added']}>
            {plan.runs.map((r) => (
              <Row key={r.id} href={`/runs/${r.id}`} name={when(r.startedAt * 1000)}>
                <td class="type-data">{r.endedAt ? duration(r.endedAt - r.startedAt) : '–'}</td>
                <td>
                  <StatusChip status={r.result} />
                </td>
                <td class="type-data">{r.snapshot ? size(r.added) : '–'}</td>
              </Row>
            ))}
          </Table>
        </Section>
      )}
    </Columns>
  )
}

/** now is the service's clock, because this computer's may differ. */
export function RunPage({ id, now, onSessionEnd }: PageProps & { id: number; now?: string }) {
  const {
    data: run,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['runs', id],
    queryFn: () => read<Run>(`/api/runs/${id}`),
  })
  const { data: plans } = usePlans()
  const { start, starting, problem } = useStartRun(onSessionEnd)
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
      <Crumbs>
        <a
          class="inline-flex min-h-touch items-center wrap-anywhere text-muted underline underline-offset-3"
          href={`/plans/${run.plan}`}
        >
          {plans?.find((p) => p.id === run.plan)?.name ?? settings.name}
        </a>
        <span class="text-muted" aria-hidden="true">
          /
        </span>
        <span>Backup · {started}</span>
      </Crumbs>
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
      {isError && <NotRead title="Could not load the run" onRetry={refetch} />}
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
                  disabledReason={plans && busyReason(run.plan, openRun(plans))}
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
          <Table label="Files that could not be read" columns={['File or folder', 'Reason']}>
            {unreadFiles.map((f, n) => (
              <tr key={n} class="border-t border-line">
                <td class="wrap-anywhere">{f.path}</td>
                <td class="type-data">{f.reason || 'See the container log'}</td>
              </tr>
            ))}
          </Table>
          {run.unread > unreadFiles.length && (
            <p class="text-muted">
              The first {unreadFiles.length.toLocaleString()} of {run.unread.toLocaleString()} are listed.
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
            ['Started', started],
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
