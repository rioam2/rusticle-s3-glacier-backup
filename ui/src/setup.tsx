import type { ComponentChildren } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { ConnectionTest } from './connection'
import { Actions, Button, TextField } from './controls'
import { Banner } from './feedback'
import { Frame, sections } from './frame'
import { Icon } from './icons'
import { KitForm } from './recovery-kit'
import { useConnectionTest } from './queries'
import { useAttempts, type Session } from './session'
import { AccountName, availableAgain, NoAnswer, Paused, useSignOut } from './sign-in'

const steps = [
  {
    name: 'Unlock',
    title: 'Enter the one-time code',
    text: 'Rusticle printed a code in the container log when it started. Only someone who can read that log can set this install up.',
  },
  {
    name: 'Admin password',
    title: 'Choose the admin password',
    text: 'You use it to sign in to this web page. It is not the repository password and not an AWS key.',
  },
  {
    name: 'Connect AWS',
    title: 'Connect to AWS',
    text: 'Paste what Terraform printed and the backup key. Rusticle tests the connection and checks that the key cannot thaw archived data or delete permanently.',
  },
  {
    name: 'Recovery kit',
    title: 'Save the recovery kit',
    text: 'If the NAS is lost, the kit and your AWS access are everything you need to get your data back. Save it before the first backup.',
  },
  { name: 'Finish', title: 'Rusticle is ready', text: 'You are signed in as admin.' },
]
const minLength = 12 // the service checks this too

const firstSteps = { connect: 2, kit: 3 }

/** onDone asks the service again how far setup is. */
export function Setup({
  state,
  onDone,
}: {
  state: Exclude<Session['state'], 'signedIn' | 'signedOut'>
  onDone: () => void
}) {
  const [typing, setStep] = useState(0)
  const signedIn = state !== 'setup'
  // Someone who is signed in starts at the step the service names, and can go on or back from there.
  const [moved, setMoved] = useState<number>()
  const step = signedIn ? (moved ?? firstSteps[state]) : typing
  const [typed, setTyped] = useState({ settingsBlock: '', keyId: '' })
  const { onSignOut, error: signOutError } = useSignOut(onDone)
  const [code, setCode] = useState('')
  const [wrong, setWrong] = useState(0)
  const { busy, failed, pause, attempt } = useAttempts()
  const heading = useRef<HTMLHeadingElement>(null)
  const movedRef = useRef(false)
  const move = (to: number) => {
    movedRef.current = true
    setStep(to)
  }
  const moveSignedIn = (to?: number) => {
    movedRef.current = true
    setMoved(to)
  }
  useEffect(() => {
    if (movedRef.current) heading.current?.focus()
  }, [step])
  useEffect(() => {
    if (wrong) document.getElementById('code')?.focus()
  }, [wrong])

  const send = async (path: string, body: Record<string, string>, onRight: () => void) => {
    const result = await attempt(path, body)
    if (result === 'right') {
      setWrong(0)
      onRight()
    }
    if (result === 'wrong') {
      setStep(0) // a restart changes the code
      setWrong(wrong + 1)
    }
    if (result === 'conflict') onDone() // someone else finished setup
  }
  const problem = pause ? (
    <Paused what="Setup" wrong="codes" minutes={pause.minutes} safe="Nothing has been changed." />
  ) : (
    failed && <NoAnswer />
  )
  const paused = pause && availableAgain(pause.reopens)
  return (
    <Frame
      sections={sections.map((section) => ({ ...section, blocked: step < 4 }))}
      onSignOut={signedIn ? onSignOut : undefined}
    >
      <div class="grid items-start gap-x-14 desktop:grid-cols-[minmax(0,1fr)_300px]">
        <div class="max-w-[680px]">
          <p class="type-overline text-muted">
            Set up Rusticle · step {step + 1} of {steps.length}
          </p>
          <h1 ref={heading} class="mt-2.5 outline-none" tabIndex={-1}>
            {steps[step].title}
          </h1>
          <p class="type-lead mt-2 mb-5 text-muted">{steps[step].text}</p>
          <span class="sr-only" role="status">
            Step {step + 1} of {steps.length}, {steps[step].title}
          </span>
          {(signOutError || problem) && <div class="mb-5">{signOutError || problem}</div>}
          {step === 2 ? (
            <ConnectForm
              typed={typed}
              onTyped={setTyped}
              connected={state === 'kit'}
              onDone={() => {
                moveSignedIn()
                onDone()
              }}
            />
          ) : step === 3 ? (
            <KitForm onBack={() => moveSignedIn(2)} onConfirmed={() => moveSignedIn(4)} onStale={onDone} />
          ) : step === 4 ? (
            <Finished onOpen={onDone} onSignOut={onSignOut} />
          ) : step === 0 ? (
            <form
              onSubmit={(e) => {
                e.preventDefault()
                send('/api/setup/code', { code }, () => move(1))
              }}
            >
              <TextField
                id="code"
                label="One-time code"
                name="code"
                autoComplete="off"
                placeholder="For example: ABCD-1234"
                value={code}
                onInput={setCode}
                hint="Printed in the container log each time Rusticle starts while setup is not finished."
                error={
                  wrong && !pause
                    ? 'That code does not match. Copy it again from the container log. Nothing has been changed.'
                    : undefined
                }
              />
              <p class="mt-4.5 text-muted">
                In Unraid, open the container menu and choose Logs. With Compose, run{' '}
                <code class="rounded-control bg-raised px-1">docker compose logs rusticle</code>.
              </p>
              <Buttons>
                <Button
                  kind="primary"
                  type="submit"
                  busy={busy}
                  disabledReason={paused ?? (code.trim() ? undefined : 'Enter the one-time code to continue.')}
                >
                  Continue
                </Button>
              </Buttons>
            </form>
          ) : (
            <PasswordForm
              busy={busy}
              paused={paused}
              onBack={() => move(0)}
              onSubmit={(password) => send('/api/setup', { code, password }, onDone)}
            />
          )}
        </div>
        <aside class="max-desktop:hidden">
          <h2 class="type-overline mb-2 text-muted">Setup steps</h2>
          <ol aria-label="Setup steps">
            {steps.map(({ name }, i) => (
              <li
                key={name}
                class={`flex items-center gap-3 border-t border-line py-2.5 ${i === step ? 'font-semibold' : 'text-muted'}`}
                aria-current={i === step ? 'step' : undefined}
              >
                {i < step ? (
                  <Icon name="check" size={20} class="text-ok" />
                ) : (
                  <span
                    class={`type-caption grid size-5 place-items-center rounded-full border ${i === step ? 'border-action bg-action font-semibold text-on-action' : 'border-field'}`}
                  >
                    {i + 1}
                  </span>
                )}
                <span class="flex-1">{name}</span>
                <span class="type-caption font-normal text-muted">
                  {i < step ? 'Done' : i === step ? 'Now' : 'Later'}
                </span>
              </li>
            ))}
          </ol>
          {step < 4 && <p class="mt-3 text-muted">The other sections open when setup is finished.</p>}
          {!signedIn && (
            <div class="mt-3.5 border-t border-line py-3.5 text-muted">
              <h2 class="type-overline mb-1.5">Why a code</h2>
              <p>
                Until setup is finished, anyone on your network who opens this page could claim it. The code proves you
                control the container.
              </p>
            </div>
          )}
        </aside>
      </div>
    </Frame>
  )
}

const Buttons = ({ children }: { children: ComponentChildren }) => (
  <div class="mt-6 border-t border-line pt-5">
    <Actions>{children}</Actions>
  </div>
)

/** Keeps the passwords to itself, so that going back clears them. */
function PasswordForm({
  busy,
  paused,
  onBack,
  onSubmit,
}: {
  busy: boolean
  paused?: string
  onBack: () => void
  onSubmit: (password: string) => void
}) {
  const [password, setPassword] = useState('')
  const [repeated, setRepeated] = useState('')
  // Errors wait until the field is left, so that nobody is corrected while typing.
  const [left, setLeft] = useState({ password: false, repeated: false })
  const length = [...password].length
  const short = length < minLength
  const differs = repeated !== password
  return (
    <form
      class="flex flex-col gap-4.5"
      onSubmit={(e) => {
        e.preventDefault()
        onSubmit(password)
      }}
    >
      <AccountName />
      <div onFocusOut={() => setLeft({ ...left, password: true })}>
        <TextField
          label="Admin password"
          name="password"
          secret
          autoComplete="new-password"
          value={password}
          onInput={setPassword}
          hint="At least 12 characters. Use a password manager if you can."
          error={
            left.password && password && short
              ? `This password has ${length} ${length === 1 ? 'character' : 'characters'}. Use at least ${minLength}.`
              : undefined
          }
        />
      </div>
      <div onFocusOut={() => setLeft({ ...left, repeated: true })}>
        <TextField
          label="Confirm admin password"
          name="confirm"
          secret
          autoComplete="new-password"
          value={repeated}
          onInput={setRepeated}
          error={
            left.repeated && repeated && differs ? 'The two passwords differ. Type the same password again.' : undefined
          }
        />
      </div>
      <Buttons>
        <Button
          kind="primary"
          type="submit"
          busy={busy}
          disabledReason={
            paused ??
            (!password
              ? 'Choose a password to continue.'
              : short || (repeated && differs)
                ? 'Fix the password to continue.'
                : differs
                  ? 'Confirm the password to continue.'
                  : undefined)
          }
        >
          Continue
        </Button>
        <Button onClick={onBack}>Back</Button>
      </Buttons>
    </form>
  )
}

const fieldNames = { settingsBlock: 'settings block', keyId: 'backup key ID', secretKey: 'backup secret key' }

/**
 * There is no way back from here: the admin password is already saved, and can't be changed yet.
 * typed outlives this step. The secret key doesn't. connected is set for someone who came back.
 */
function ConnectForm({
  typed,
  onTyped,
  connected,
  onDone,
}: {
  typed: { settingsBlock: string; keyId: string }
  onTyped: (typed: { settingsBlock: string; keyId: string }) => void
  connected: boolean
  onDone: () => void
}) {
  const [secretKey, setSecretKey] = useState('')
  const form = { ...typed, secretKey }
  const { test, run, clear } = useConnectionTest('/api/connection', onDone)
  const refused = test.refusal?.field
  useEffect(() => {
    if (refused) document.getElementById(refused)?.focus()
  }, [refused])
  const field = (name: keyof typeof form) => ({
    id: name,
    name,
    value: form[name],
    onInput: (value: string) => {
      if (name === 'secretKey') setSecretKey(value)
      else onTyped({ ...typed, [name]: value })
      clear() // the result was about other values
    },
    error: refused === name ? test.refusal!.error : undefined,
  })
  const tested = !test.busy && test.checks
  const incomplete = !form.settingsBlock.trim() || !form.keyId.trim() || !form.secretKey.trim()
  return (
    <form
      class="flex flex-col gap-4.5"
      onSubmit={(e) => {
        e.preventDefault()
        run(form)
      }}
    >
      <fieldset class="flex min-w-0 flex-col gap-4.5" disabled={test.busy}>
        <legend class="sr-only">Settings block and backup key</legend>
        <TextField
          {...field('settingsBlock')}
          label="Settings block"
          multiline={6}
          placeholder="Paste the settings block here"
          hint="Paste the text Terraform printed after it finished. It holds no secrets."
        />
        <TextField {...field('keyId')} label="Backup key ID" autoComplete="off" placeholder="AKIA…" />
        <TextField
          {...field('secretKey')}
          label="Backup secret key"
          secret
          autoComplete="off"
          hint="Stored encrypted on this NAS and never shown again."
        />
      </fieldset>
      {location.protocol === 'http:' && (
        <Banner tone="warn" title="This page uses plain HTTP">
          Anyone on your network could read what you type here. Use it only on a network you trust, or put Rusticle
          behind HTTPS.
        </Banner>
      )}
      <ConnectionTest
        test={test}
        passed="Rusticle can reach every repository in the settings block. The key cannot thaw archived data or permanently delete anything. The settings block and the key are saved. After the first backup, test the connection again in Settings to confirm that the key cannot read archived data."
      />
      <Buttons>
        {tested && (
          <Button
            kind="primary"
            onClick={onDone}
            disabledReason={test.passed ? undefined : 'The test has to pass to continue.'}
          >
            Continue
          </Button>
        )}
        <Button
          kind={tested || test.busy ? 'secondary' : 'primary'}
          icon={tested ? 'refresh' : undefined}
          type="submit"
          busy={test.busy}
          disabledReason={
            incomplete
              ? 'Paste the settings block and enter the backup key to test.'
              : refused && `Fix the ${fieldNames[refused]} to test.`
          }
        >
          {test.busy ? 'Testing…' : tested ? 'Test again' : 'Test connection'}
        </Button>
        {connected && !tested && !test.busy && <Button onClick={onDone}>Keep the saved connection</Button>}
      </Buttons>
    </form>
  )
}

const Finished = ({ onOpen, onSignOut }: { onOpen: () => void; onSignOut: () => void }) => (
  <div class="flex flex-col gap-4">
    <Banner tone="ok" title="Setup is complete">
      Rusticle is connected to AWS and the recovery kit is saved. Nothing is backed up yet. Create a plan to choose
      folders and a storage class, then run it.
    </Banner>
    <Banner tone="info" title="The AWS missed-backup alarm starts off">
      That way it cannot fire before there is a backup to miss. Enable it with Terraform after the first backup has
      succeeded.
    </Banner>
    <Buttons>
      <Button kind="primary" href="/plans/new">
        Create a plan
      </Button>
      <Button onClick={onOpen}>Open the overview</Button>
      <Button onClick={onSignOut}>Sign out</Button>
    </Buttons>
  </div>
)
