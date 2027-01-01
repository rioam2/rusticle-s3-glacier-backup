import { useEffect, useRef, useState } from 'preact/hooks'
import { Actions, Button, TextField } from './controls'
import { CodeBlock } from './data'
import { Banner } from './feedback'
import { Frame } from './frame'
import { signOut, useAttempts, type Session } from './session'

const endings = {
  inactivity:
    'Your session ended after 12 hours with no activity. Nothing running on the server was stopped. Sign in to carry on where you were.',
  unknown:
    'Your session is no longer valid. Rusticle may have restarted, the admin password may have changed, or you signed out in another tab. Sign in to carry on where you were.',
}

/** Lets password managers save the password under a name. */
export const AccountName = () => (
  <input type="text" name="username" autoComplete="username" value="admin" readOnly hidden />
)

export const NoAnswer = () => (
  <Banner tone="danger" title="Rusticle could not do this" takeFocus>
    Your stored backups are not affected. Check that the container is running and read its log, then try again.
  </Banner>
)

/** Returns what to do on "Sign out", and the error to show after a failure. */
export function useSignOut(onDone: () => void) {
  const [failed, setFailed] = useState(false)
  const onSignOut = () => {
    setFailed(false) // so that a second failure is announced again
    signOut().then(onDone, () => setFailed(true))
  }
  const error = failed && (
    <Banner tone="danger" title="Rusticle could not sign you out" takeFocus>
      You are still signed in. Your stored backups are not affected. Check that the container is running and read its
      log, then try again.
    </Banner>
  )
  return { onSignOut, error }
}

export function Paused({ what, wrong, minutes, safe }: { what: string; wrong: string; minutes: number; safe: string }) {
  return (
    <Banner tone="warn" title={`${what} is paused`} takeFocus>
      Too many wrong {wrong} in a row. Try again in about {minutes} {minutes === 1 ? 'minute' : 'minutes'}. {safe}
    </Banner>
  )
}

/** Rounded up to the minute, so that it is never too early. */
export const availableAgain = (reopens: Date) =>
  `Available again at ${new Date(Math.ceil(reopens.getTime() / 60_000) * 60_000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}.`

type SignInProps = { ended?: Session['ended']; onDone: () => void }

export function SignIn(props: SignInProps) {
  const [forgot, setForgot] = useState(false)
  return (
    <Frame>
      <div class="mx-auto flex max-w-[440px] flex-col gap-4 desktop:pt-6">
        {forgot ? (
          <ResetHelp onBack={() => setForgot(false)} />
        ) : (
          <SignInForm {...props} onForgot={() => setForgot(true)} />
        )}
      </div>
    </Frame>
  )
}

function ResetHelp({ onBack }: { onBack: () => void }) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => heading.current?.focus(), [])
  return (
    <>
      <h1 ref={heading} class="outline-none" tabIndex={-1}>
        Reset the admin password
      </h1>
      <p class="text-muted">
        Resetting needs access to the NAS, so nobody on the network can do it from this page. Run one of these commands
        on the NAS. It asks for a new password and signs everyone out. Your backups, keys and settings are not touched.
      </p>
      <p>With Compose, in the folder with your Compose file:</p>
      <CodeBlock>docker compose exec rusticle rusticle reset-password</CodeBlock>
      <p>Without Compose. If your container has another name, put it in place of the first “rusticle”:</p>
      <CodeBlock>docker exec -it rusticle rusticle reset-password</CodeBlock>
      <Actions>
        <Button onClick={onBack}>Back to sign in</Button>
      </Actions>
    </>
  )
}

function SignInForm({ ended, onDone, onForgot }: SignInProps & { onForgot: () => void }) {
  const [password, setPassword] = useState('')
  const [wrong, setWrong] = useState(0)
  const { busy, failed, pause, attempt } = useAttempts()
  useEffect(() => document.getElementById('password')?.focus(), [wrong])
  const submit = async (e: Event) => {
    e.preventDefault()
    const result = await attempt('/api/session', { password })
    if (result === 'right' || result === 'conflict') onDone()
    if (result === 'wrong') setWrong(wrong + 1)
  }
  return (
    <>
      <div>
        <h1>Sign in</h1>
        <p class="type-lead mt-1.5 text-muted">Use the admin password you chose during setup.</p>
      </div>
      {pause ? (
        <Paused
          what="Sign in"
          wrong="passwords"
          minutes={pause.minutes}
          safe="Backups keep running while you wait, and nothing has changed."
        />
      ) : failed ? (
        <NoAnswer />
      ) : (
        ended &&
        !wrong && (
          <Banner tone="warn" title="You were signed out">
            {endings[ended]}
          </Banner>
        )
      )}
      <form class="grid gap-4" onSubmit={submit}>
        <AccountName />
        {/* The key hides the password again after a wrong attempt. */}
        <TextField
          key={wrong}
          id="password"
          label="Admin password"
          name="password"
          secret
          autoComplete="current-password"
          value={password}
          onInput={setPassword}
          error={wrong && !pause ? 'That password is not correct. Check for a typo and try again.' : undefined}
        />
        <Button kind="primary" type="submit" busy={busy} disabledReason={pause && availableAgain(pause.reopens)}>
          Sign in
        </Button>
        <div class="text-center">
          <Button kind="link" onClick={onForgot}>
            Forgot the password?
          </Button>
        </div>
      </form>
    </>
  )
}
