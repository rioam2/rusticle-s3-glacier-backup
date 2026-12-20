import { render } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import './base.css'
import { Button } from './controls'
import { Banner } from './feedback'
import { Frame } from './frame'
import { useLive } from './live'
import { getSession, signOut, type Session } from './session'
import { Setup } from './setup'
import { SignIn } from './sign-in'

function App() {
  const [session, setSession] = useState<Session>()
  const [failed, setFailed] = useState(false)
  const load = () => {
    getSession().then(setSession, () => setFailed(true))
  }
  useEffect(load, [])
  if (session?.state === 'setup') return <Setup onDone={load} />
  if (session?.state === 'signedOut') return <SignIn ended={session.ended} onDone={load} />
  if (session) return <Overview onSessionEnd={setSession} />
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

function Overview({ onSessionEnd }: { onSessionEnd: (session: Session) => void }) {
  const [signOutFailed, setSignOutFailed] = useState(false)
  const onSignOut = () => {
    setSignOutFailed(false) // so that a second failure is announced again
    signOut().then(
      () => onSessionEnd({ state: 'signedOut' }),
      () => setSignOutFailed(true),
    )
  }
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
      sections={[{ name: 'Overview', href: '/' }]}
      current="Overview"
      attention={[...(problem ? [problem] : []), ...(state?.attention ?? [])]}
      lostAt={lostAt}
      onSignOut={onSignOut}
    >
      <div class="flex flex-col gap-4">
        <h1>Overview</h1>
        {signOutFailed && (
          <Banner tone="danger" title="Rusticle could not sign you out" takeFocus>
            You are still signed in. Your stored backups are not affected. Check that the container is running and read
            its log, then try again.
          </Banner>
        )}
        <p>
          Nothing is backed up yet, because this version can’t make backups. This page only shows that the service runs.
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
      </div>
    </Frame>
  )
}

render(<App />, document.getElementById('app')!)
