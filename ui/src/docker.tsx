import { Button, FolderPicker, Select, Switch, TextField } from './controls'
import { Part } from './data'
import { Banner } from './feedback'
import { count, sentence } from './format'
import { maxStopHours } from './plan-data'
import { useContainers, usePlans, useTestDocker } from './queries'
import { NoAnswer } from './sign-in'

const guide = 'https://github.com/rioam2/rusticle-s3-glacier-backup/blob/main/docs/guides/stop-containers.md'

/** Turns access to Docker on and off. The section that it is in saves it. */
export function DockerAccess({
  on,
  endpoint,
  onChange,
  onSessionEnd,
}: {
  on: boolean
  endpoint: string
  onChange: (to: { stops?: boolean; endpoint?: string }) => void
  onSessionEnd: () => void
}) {
  const { data: plans } = usePlans()
  const test = useTestDocker(onSessionEnd)
  const { data: tested } = test
  const depending = plans?.filter((p) => p.containers.length).map((p) => p.name) ?? []
  // Only the test can tell for sure.
  const raw = tested ? tested.unrestricted : endpoint.trim().startsWith('unix:')
  return (
    <Part title="Stopping containers">
      <Switch
        checked={on}
        onChange={(stops) => {
          test.reset()
          onChange({ stops })
        }}
      >
        Allow stopping containers
      </Switch>
      {!on && (
        <p class="max-w-[700px] text-muted">
          Rusticle has no control over your NAS. Turn it on only to stop containers during a backup, such as databases.
        </p>
      )}
      <div class="mt-2 flex flex-col gap-3 empty:hidden">
        {!on && depending.length > 0 && (
          <Banner tone="warn" title={`Backups fail without it: ${depending.join(', ')}`}>
            These plans stop containers. Turn it on, or edit them so that they stop none. Your stored backups are not
            affected.
          </Banner>
        )}
        {on && (
          <>
            <div class="max-w-[420px]">
              <TextField
                label="Docker endpoint"
                placeholder="tcp://socket-proxy:2375"
                autoComplete="off"
                hint="Use a restricted socket proxy, not the raw socket."
                value={endpoint}
                onInput={(value) => {
                  test.reset()
                  onChange({ endpoint: value })
                }}
              />
            </div>
            <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
              <Button
                busy={test.isPending}
                disabledReason={endpoint.trim() ? undefined : 'Enter the endpoint first.'}
                onClick={() => test.mutate(endpoint)}
              >
                {test.isPending ? 'Testing…' : 'Test'}
              </Button>
              <span role="status" class="text-muted">
                {tested &&
                  !tested.problem &&
                  `Connected. ${count(tested.containers, 'container')} visible. Rusticle never stops itself.`}
              </span>
            </div>
            {test.isError && <NoAnswer />}
            {tested?.problem && (
              <Banner tone="danger" title="Rusticle can’t use this endpoint" takeFocus>
                {sentence(tested.problem)} Your stored backups are not affected.
              </Banner>
            )}
            {raw && (
              <Banner
                tone="warn"
                title="This looks like the raw Docker socket"
                actions={<Button href={guide}>Read how to set up the proxy</Button>}
              >
                Anyone who gets into Rusticle could then control every container on this NAS. A restricted socket proxy
                allows only listing, starting and stopping them. Rusticle also works without one, but use the proxy.
              </Banner>
            )}
          </>
        )}
      </div>
    </Part>
  )
}

const list = (names: string[]) => names.join(', ')

/** Chooses the containers that a plan stops. chosen is undefined if it stops none. */
export function StopContainers({
  id,
  chosen,
  onChange,
  runLate,
  onRunLate,
  stopHours,
  onStopHours,
  hoursError,
  error,
}: {
  id: string
  chosen?: string[]
  onChange: (chosen?: string[]) => void
  runLate: boolean
  onRunLate: (late: boolean) => void
  stopHours: string
  onStopHours: (hours: string) => void
  hoursError?: string
  error?: string
}) {
  const { data, isError, isFetching, refetch } = useContainers()
  const off = data?.on === false
  const offered = data?.containers ?? []
  const stopping = new Set(chosen)
  // As the service does: a container that shares the network of one that stops has to stop too.
  for (const _ of offered)
    for (const c of offered) if (c.running && c.networkOf && stopping.has(c.networkOf)) stopping.add(c.name)
  const note = (c: (typeof offered)[number]) => {
    const first = c.needs.filter((name) => stopping.has(name))
    if (!c.running) return 'not running, so it is left alone'
    if (stopping.has(c.name) && !chosen?.includes(c.name))
      return `shares the network of ${c.networkOf}, so it stops too`
    return first.length ? `depends on ${list(first)}, stopped first` : 'running'
  }
  const usedByRusticle = 'Rusticle uses it: stopping it ends this feature'
  const choices = [
    ...offered.map((c) => {
      const isChosen = chosen?.includes(c.name)
      return {
        path: c.name,
        note: c.proxy ? usedByRusticle : note(c),
        // One that was chosen earlier can still be taken out.
        disabledReason: c.proxy && !isChosen ? usedByRusticle : undefined,
      }
    }),
    ...(chosen ?? [])
      .filter((name) => !offered.some((c) => c.name === name))
      .map((path) => ({ path, note: data && !off && !data.problem ? 'not found now, so it is skipped' : undefined })),
  ]
  return (
    <>
      <Switch
        checked={!!chosen}
        disabledReason={
          off && !chosen
            ? 'Not available: Docker access is off. Add a Docker endpoint in Settings to choose containers. Rusticle has no control over your NAS until you do.'
            : undefined
        }
        onChange={(on) => onChange(on ? [] : undefined)}
      >
        Stop containers during the backup
      </Switch>
      {chosen && (
        <>
          {off && (
            <Banner tone="warn" title="Docker access is off">
              The backups of this plan fail until you add a Docker endpoint in Settings, or turn this off.
            </Banner>
          )}
          {(isError || data?.problem) && (
            <Banner
              tone="danger"
              title="The containers could not be read"
              actions={
                <Button icon="refresh" busy={isFetching} onClick={() => refetch()}>
                  Try again
                </Button>
              }
            >
              {data?.problem ? sentence(data.problem) : 'Rusticle did not answer.'} Your stored backups are not
              affected. Check the Docker endpoint in Settings.
            </Banner>
          )}
          {!data && !isError && <p role="status">Reading the containers…</p>}
          {choices.length > 0 && (
            <FolderPicker
              label="Containers to stop"
              id={id}
              plain
              folders={choices}
              chosen={chosen}
              onChange={onChange}
              error={error}
            />
          )}
          {data?.on && !data.problem && !choices.length && (
            <p class="text-muted">Docker has no containers besides Rusticle.</p>
          )}
          <div class="max-w-[260px]">
            <TextField
              label="Longest time stopped"
              id="plan-stop-hours"
              unit="hours"
              autoComplete="off"
              hint={`Containers restart when this runs out and the backup carries on, ending as succeeded with warnings. A first upload can take days. At most ${maxStopHours} hours.`}
              value={stopHours}
              onInput={onStopHours}
              error={hoursError}
            />
          </div>
          <p class="max-w-[600px] text-muted">
            Dependents are stopped first and restarted in reverse. Containers restart as soon as the backup ends, even
            if it fails or Rusticle crashes. Rusticle and containers that share its network are not listed.
          </p>
          <div class="max-w-[420px]">
            <Select
              label="If another backup is running at its time"
              value={runLate ? 'late' : 'skip'}
              options={[
                { value: 'skip', label: 'Skip to the next time' },
                { value: 'late', label: 'Wait and run late' },
              ]}
              onChange={(value) => onRunLate(value === 'late')}
              hint={
                runLate
                  ? 'The containers stop whenever it is its turn, which may be in the daytime.'
                  : 'It waits for 5 minutes. After that it is skipped, and its runs say so. Choose a time when no other backup runs.'
              }
            />
          </div>
          <p class="max-w-[600px] text-muted">
            Plans that stop containers are never retried or caught up outside their schedule. A backup that you start
            yourself always waits for its turn.
          </p>
        </>
      )}
    </>
  )
}
