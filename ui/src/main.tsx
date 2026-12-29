import { QueryClient, QueryClientProvider, useQueryClient } from '@tanstack/preact-query'
import { render } from 'preact'
import { useCallback, useEffect, useState } from 'preact/hooks'
import './base.css'
import { Actions, Button } from './controls'
import { Banner } from './feedback'
import { Frame, sections } from './frame'
import { duration, timeLeft } from './format'
import { percentOf, useLive, type LiveRun } from './live'
import { runSteps } from './plan-data'
import { PlanForm } from './plan-form'
import { PlanPage, Plans, RunPage } from './plans'
import { alertsKey, runsKey } from './queries'
import { Runs } from './runs'
import { getSession, type Session } from './session'
import { Settings } from './settings'
import { Setup } from './setup'
import { SignIn, useSignOut } from './sign-in'

function App() {
  const [session, setSession] = useState<Session>()
  const [failed, setFailed] = useState(false)
  const load = () => {
    getSession().then(setSession, () => setFailed(true))
  }
  useEffect(load, [])
  if (session?.state === 'setup' || session?.state === 'connect' || session?.state === 'kit')
    return <Setup state={session.state} onDone={load} />
  if (session?.state === 'signedOut') return <SignIn ended={session.ended} onDone={load} />
  if (session) return <SignedIn onSessionEnd={setSession} />
  return (
    <Frame>
      {failed ? (
        <div class="flex flex-col gap-4">
          <h1>Can’t open Rusticle</h1>
          <Banner
            tone="danger"
            title="Rusticle did not answer"
            takeFocus
            actions={<Button onClick={() => location.reload()}>Reload page</Button>}
          >
            Your stored backups are not affected. Check that the container is running and read its log.
          </Banner>
        </div>
      ) : (
        <p role="status">Opening Rusticle…</p>
      )}
    </Frame>
  )
}

function SignedIn({ onSessionEnd }: { onSessionEnd: (session: Session) => void }) {
  const { onSignOut, error: signOutError } = useSignOut(() => onSessionEnd({ state: 'signedOut' }))
  const [, section, id, action] = location.pathname.split('/')
  const current = { settings: 'Settings', plans: 'Plans', runs: 'Runs' }[section] ?? 'Overview'
  const ended = useCallback(() => onSessionEnd({ state: 'signedOut', ended: 'unknown' }), [onSessionEnd])
  const { state, lostAt } = useLive(onSessionEnd)
  const queryClient = useQueryClient()
  // Live updates say that a run started, stalled, was cancelled, ended or waits, or that an alert failed. The pages then read it again.
  const runs =
    state &&
    [
      state.lastEnded,
      ...state.running.map((r) => `${r.id} ${r.stalled} ${r.cancelled}`),
      'queued',
      ...state.queued,
    ].join()
  const attention = state?.attention.map((a) => a.text).join()
  useEffect(() => {
    if (runs) queryClient.invalidateQueries({ queryKey: runsKey })
  }, [queryClient, runs])
  useEffect(() => {
    if (runs) queryClient.invalidateQueries({ queryKey: alertsKey })
  }, [queryClient, runs, attention])
  const problem =
    state?.status === 'unhealthy'
      ? {
          title: 'Rusticle is unhealthy',
          text: `${state.error}. Your stored backups are not affected. Check the container log.`,
        }
      : undefined
  return (
    <Frame
      sections={sections}
      current={current}
      attention={[...(problem ? [problem] : []), ...(state?.attention ?? [])]}
      running={state?.running.map((r) => ({
        title: `Backup · ${r.name}`,
        status: r.stalled ? 'stalled' : 'running',
        summary: `Backup · ${r.name} · ${doing(r)}`,
        progress: r.cancelled ? 'Cancelling' : r.stalled ? 'No progress' : runSteps[r.progress.step],
        percent: r.stalled || r.cancelled ? undefined : percentOf(r),
        elapsed: duration(Date.parse(state.time) / 1000 - r.startedAt),
        estimate: timeLeft(r),
        href: `/runs/${r.id}`,
      }))}
      lostAt={lostAt}
      onSignOut={onSignOut}
    >
      <div class="flex flex-col gap-4">
        {signOutError}
        {section === 'settings' ? (
          <Settings section={id} now={state?.time} onSessionEnd={ended} />
        ) : section === 'runs' && !id ? (
          <Runs now={state?.time} />
        ) : section === 'runs' ? (
          <RunPage id={Number(id)} live={state} now={state?.time} onSessionEnd={ended} />
        ) : section === 'plans' && !id ? (
          <Plans now={state?.time} onSessionEnd={ended} />
        ) : section === 'plans' && id === 'new' ? (
          <PlanForm now={state?.time} onSessionEnd={ended} />
        ) : section === 'plans' && action === 'edit' ? (
          <PlanForm id={Number(id)} now={state?.time} onSessionEnd={ended} />
        ) : section === 'plans' ? (
          <PlanPage id={Number(id)} live={state} now={state?.time} onSessionEnd={ended} />
        ) : (
          <>
            <h1>Overview</h1>
            <p>This page only shows that the service runs. Your backups and their results are under Runs.</p>
            <Actions>
              <Button href="/runs">Open Runs</Button>
            </Actions>
            {problem ? (
              <Banner tone="danger" title={problem.title} takeFocus>
                {problem.text}
              </Banner>
            ) : state ? (
              <Banner tone="ok" title="The service is running">
                Using rustic {state.rustic}.
              </Banner>
            ) : (
              <p role="status">Checking the service…</p>
            )}
          </>
        )}
      </div>
    </Frame>
  )
}

function doing(run: LiveRun) {
  if (run.cancelled) return 'cancelling'
  if (run.stalled) return 'stalled'
  const percent = percentOf(run)
  return percent === undefined ? 'running' : `running ${percent}%`
}

const defaults = {
  networkMode: 'always', // the service is on the local network, which works without internet
  gcTime: 0, // otherwise the secret key a test was sent stays in memory after its page is gone
} as const
const queryClient = new QueryClient({ defaultOptions: { queries: { ...defaults, retry: false }, mutations: defaults } })

render(
  <QueryClientProvider client={queryClient}>
    <App />
  </QueryClientProvider>,
  document.getElementById('app')!,
)
