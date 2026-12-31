import { Button } from './controls'
import { Log } from './data'
import { useRunLog } from './queries'

const clock = (time: number) =>
  new Date(time * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** The end of a run's log. lines is how many there are while it runs. output shows once the log is gone. */
export function RunLog({ run, lines, output }: { run: number; lines?: number; output: string }) {
  const { data: log, isError, refetch } = useRunLog(run, lines)
  if (log === null && !output) return <p class="text-muted">There is no log of this run. Logs are kept for 30 days.</p>
  return (
    <section class="flex flex-col gap-2" aria-labelledby="log">
      <h2 id="log" class="type-overline text-muted">
        {log === null ? 'Last messages from rustic' : 'Log'}
      </h2>
      {log === null && (
        <pre class="type-data rounded-control border border-line bg-ground p-3 wrap-anywhere whitespace-pre-wrap">
          {output}
        </pre>
      )}
      {isError && (
        <div class="flex flex-wrap items-center gap-x-4 text-muted">
          The log could not be read. The run and your stored backups are not affected.
          <Button onClick={() => refetch()}>Try again</Button>
        </div>
      )}
      {log && (
        <>
          <Log
            label="Run log"
            lines={log.lines.map(({ time, level, text }) => ({
              time: time === null ? '' : clock(time),
              text,
              level: ({ '': undefined, WARN: 'warn', ERROR: 'error' } as const)[level],
            }))}
          />
          <div class="flex flex-wrap items-center gap-x-4 text-muted">
            {log.more && 'Showing the last 200 lines.'}
            <Button kind="link" icon="download" href={`/api/runs/${run}/log.txt`}>
              Download full log
            </Button>
          </div>
        </>
      )}
    </section>
  )
}
