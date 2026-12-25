import { QueryClient, QueryClientProvider } from '@tanstack/preact-query'
import { render } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import './base.css'
import { Button } from './controls'
import { Banner } from './feedback'
import { Frame } from './frame'
import { useLive } from './live'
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

/** Each section has its own address, which the service answers with this same page. */
const sections = [
  { name: 'Overview', href: '/' },
  { name: 'Settings', href: '/settings' },
]

function SignedIn({ onSessionEnd }: { onSessionEnd: (session: Session) => void }) {
  const { onSignOut, error: signOutError } = useSignOut(() => onSessionEnd({ state: 'signedOut' }))
  const current = location.pathname === '/settings' ? 'Settings' : 'Overview'
  const { state, lostAt } = useLive(onSessionEnd)
  const problem =
    state?.status === 'unhealthy'
      ? {
          title: 'Rusticle is unhealthy',
          text: `${state.error}. No backups exist yet, so none are affected. Check the container log.`,
        }
      : undefined
  return (
    <Frame
      sections={sections}
      current={current}
      attention={[...(problem ? [problem] : []), ...(state?.attention ?? [])]}
      lostAt={lostAt}
      onSignOut={onSignOut}
    >
      <div class="flex flex-col gap-4">
        <h1>{current}</h1>
        {signOutError}
        {current === 'Settings' ? (
          <Settings onSessionEnd={() => onSessionEnd({ state: 'signedOut', ended: 'unknown' })} />
        ) : (
          <>
            <p>
              Nothing is backed up yet, because this version can’t make backups. This page only shows that the service
              runs.
            </p>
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
