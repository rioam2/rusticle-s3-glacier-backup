import { useState } from 'preact/hooks'
import { Button, Select } from './controls'
import { EmptyState, Row, Table } from './data'
import { count, duration, size, when } from './format'
import { maxRetries, neverStarted, runningRun, runStatus, type Run } from './plan-data'
import { NotRead, stalledFor } from './plans'
import { useHistory, usePlans } from './queries'
import { StatusChip } from './status'

const results = [
  { value: '', label: 'Any result' },
  { value: 'succeeded', label: 'Succeeded' },
  { value: 'succeededWithWarnings', label: 'Succeeded with warnings' },
  { value: 'failed', label: 'Failed' },
  { value: 'cancelled', label: 'Cancelled or skipped' },
  { value: 'interrupted', label: 'Interrupted' },
  { value: 'running', label: 'Running' },
]

/** What a row says besides its status. */
function rowNote(run: Run) {
  if (run.result === 'running' && run.cancelledAt) return 'Cancelling'
  if (run.stalledSince) return 'No progress. Other plans wait behind it'
  if (run.retryAt) return `${run.problem?.title}. Tries again ${when(run.retryAt * 1000)}`
  if (run.result === 'failed' && run.retry === maxRetries)
    return `${run.problem?.title}. All ${maxRetries} retries failed`
  return run.problem?.title
}

export function Runs({ now }: { now?: string }) {
  const [plan, setPlan] = useState('')
  const [result, setResult] = useState('')
  const { data: plans } = usePlans()
  const { data, isError, dataUpdatedAt, refetch, fetchNextPage, hasNextPage, isFetchingNextPage } = useHistory(
    plan,
    result,
  )
  const runs = data?.pages.flatMap((p) => p.runs)
  const total = data?.pages.at(-1)!.total ?? 0
  const running = plans && runningRun(plans)
  const waiting = result
    ? []
    : (plans ?? [])
        .filter((p) => p.queuedAt && (!plan || p.id === Number(plan)))
        .toSorted((a, b) => a.queuedAt! - b.queuedAt!)
  const nothing = runs?.length === 0 && !waiting.length
  const filtered = !!plan || !!result
  return (
    <>
      <div>
        <h1>Runs</h1>
        <p class="type-lead mt-2 text-muted">
          Every backup, newest first. {!filtered && total > 0 && `${count(total, 'run')}. `}Runs are kept for a year.
        </p>
      </div>
      {(filtered || !nothing) && (
        <div class="grid max-w-[560px] gap-3 desktop:grid-cols-2">
          <Select
            label="Plan"
            value={plan}
            options={[
              { value: '', label: 'All plans' },
              ...(plans ?? []).map((p) => ({ value: String(p.id), label: p.name })),
            ]}
            onChange={setPlan}
          />
          <Select label="Result" value={result} options={results} onChange={setResult} />
        </div>
      )}
      {isError && <NotRead title="Could not load runs" readAt={dataUpdatedAt} onRetry={refetch} />}
      {!runs && !isError && <p role="status">Reading the runs…</p>}
      {nothing &&
        (filtered ? (
          <EmptyState
            title="No runs match these filters"
            action={
              <Button
                onClick={() => {
                  setPlan('')
                  setResult('')
                }}
              >
                Clear filters
              </Button>
            }
          >
            Nothing was deleted. Other runs are still there.
          </EmptyState>
        ) : (
          <EmptyState
            title="No runs yet"
            action={
              <Button kind="primary" href={plans?.length ? '/plans' : '/plans/new'}>
                {plans?.length ? 'Open Plans' : 'Create a plan'}
              </Button>
            }
          >
            Runs appear here after the first backup.{' '}
            {plans?.length ? 'Run a plan now.' : 'Create a plan, then run it now.'}
          </EmptyState>
        ))}
      {runs && !nothing && (
        <>
          <Table label="Runs" columns={['Started', 'Plan', 'Kind', 'Took', 'Result', 'Added']}>
            {waiting.map((p) => (
              <Row key={`plan ${p.id}`} href={`/plans/${p.id}`} name="Not yet">
                <td class="wrap-break-word">{p.name}</td>
                <td>Backup</td>
                <td class="type-data">waiting</td>
                <td>
                  <StatusChip status="queued" />
                  <p class="type-caption mt-1 text-muted">
                    {running ? `Waiting for the ${running.settings.name} backup` : 'It starts in a moment'}
                  </p>
                </td>
                <td class="type-data">–</td>
              </Row>
            ))}
            {runs.map((r) => {
              const note = rowNote(r)
              return (
                <Row key={r.id} href={`/runs/${r.id}`} name={when(r.startedAt * 1000)}>
                  <td class="wrap-break-word">{r.settings.name}</td>
                  <td>Backup</td>
                  <td class="type-data">
                    {neverStarted(r)
                      ? '–'
                      : r.endedAt
                        ? duration(r.endedAt - r.startedAt)
                        : r.result === 'running'
                          ? 'in progress'
                          : '–'}
                  </td>
                  <td>
                    <StatusChip status={runStatus(r)} detail={stalledFor(now, r)} />
                    {note && <p class="type-caption mt-1 max-w-[340px] wrap-anywhere text-muted">{note}</p>}
                  </td>
                  <td class="type-data">{r.endedAt ? size(r.added) : '–'}</td>
                </Row>
              )
            })}
          </Table>
          <div class="flex flex-wrap items-center justify-between gap-3 text-muted">
            <p role="status">
              Showing {runs.length.toLocaleString()} of {total.toLocaleString()}
            </p>
            {hasNextPage && (
              <Button busy={isFetchingNextPage} onClick={() => fetchNextPage()}>
                Show {Math.min(25, total - runs.length)} more
              </Button>
            )}
          </div>
        </>
      )}
    </>
  )
}
