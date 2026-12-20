import type { ComponentChildren } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { Actions, Button, TextField } from './controls'
import { Frame } from './frame'
import { Icon } from './icons'
import { useAttempts } from './session'
import { AccountName, availableAgain, NoAnswer, Paused } from './sign-in'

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
]
const minLength = 12 // the service checks this too

export function Setup({ onDone }: { onDone: () => void }) {
  const [step, setStep] = useState(0)
  const [code, setCode] = useState('')
  const [wrong, setWrong] = useState(0)
  const { busy, failed, pause, attempt } = useAttempts()
  const heading = useRef<HTMLHeadingElement>(null)
  const movedRef = useRef(false)
  const move = (to: number) => {
    movedRef.current = true
    setStep(to)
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
    <Frame sections={[{ name: 'Overview', href: '/', blocked: true }]}>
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
          {problem && <div class="mb-5">{problem}</div>}
          {step === 0 ? (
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
          <p class="mt-3 text-muted">The other sections open when setup is finished.</p>
          <div class="mt-3.5 border-t border-line py-3.5 text-muted">
            <h2 class="type-overline mb-1.5">Why a code</h2>
            <p>
              Until setup is finished, anyone on your network who opens this page could claim it. The code proves you
              control the container.
            </p>
          </div>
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
