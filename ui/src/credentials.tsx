import type { ComponentChildren } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import { ConnectionTest } from './connection'
import { Button, TextField } from './controls'
import { CodeBlock, Disclosure } from './data'
import { Dialog, Done } from './feedback'
import { useNewPassword } from './new-password'
import { useConnectionTest, type Connection } from './queries'
import { useAttempts } from './session'
import { AccountName, availableAgain, NoAnswer, Paused } from './sign-in'

const Consequences = ({ children }: { children: ComponentChildren }) => (
  <ul class="border-b border-line text-muted [&>li]:border-t [&>li]:border-line [&>li]:py-2.5">{children}</ul>
)

const DialogButtons = ({ children }: { children: ComponentChildren }) => (
  <div class="flex flex-wrap justify-end gap-3 border-t border-line pt-4">{children}</div>
)

const Cancel = ({ onClick }: { onClick: () => void }) => (
  <Button
    // oxlint-disable-next-line jsx-a11y/no-autofocus -- a dialog has to take the focus, and this is the safe choice
    autoFocus
    onClick={onClick}
  >
    Cancel
  </Button>
)

type FormProps = { onCancel: () => void; onDone: () => void; onSessionEnd: () => void }

export function ChangePassword({ onSessionEnd }: { onSessionEnd: () => void }) {
  const [open, setOpen] = useState(false)
  const [changed, setChanged] = useState(false)
  return (
    <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
      <Button
        onClick={() => {
          setChanged(false)
          setOpen(true)
        }}
      >
        Change the admin password
      </Button>
      <span role="status">{changed && <Done>Changed. Other browsers are signed out.</Done>}</span>
      <Dialog open={open} title="Change the admin password" onClose={() => setOpen(false)}>
        {open && ( // unmounted when closed, so that the passwords don't stay
          <PasswordForm
            onCancel={() => setOpen(false)}
            onDone={() => {
              setChanged(true)
              setOpen(false)
            }}
            onSessionEnd={onSessionEnd}
          />
        )}
      </Dialog>
    </div>
  )
}

function PasswordForm({ onCancel, onDone, onSessionEnd }: FormProps) {
  const [current, setCurrent] = useState('')
  const [wrong, setWrong] = useState(0)
  const chosen = useNewPassword({
    label: 'New password',
    repeatLabel: 'Repeat the new password',
    hint: 'A long phrase is better than a short complex one.',
  })
  const { busy, failed, pause, attempt } = useAttempts()
  useEffect(() => {
    if (wrong) document.getElementById('current-password')?.focus()
  }, [wrong])
  return (
    <form
      class="flex flex-col gap-3.5"
      onSubmit={async (e) => {
        e.preventDefault()
        const result = await attempt('/api/password', { current, new: chosen.password })
        if (result === 'right') onDone()
        if (result === 'wrong') setWrong(wrong + 1)
        if (result === 'signedOut') onSessionEnd()
      }}
    >
      <p class="text-muted">
        You stay signed in on this browser. Other signed-in browsers are signed out. This is the password for this web
        page only. It is unrelated to the repository password.
      </p>
      {pause ? (
        <Paused
          what="Changing the password"
          wrong="passwords"
          minutes={pause.minutes}
          safe="Backups keep running while you wait, and nothing has changed."
        />
      ) : (
        failed && <NoAnswer />
      )}
      <AccountName />
      <TextField
        id="current-password"
        label="Current password"
        name="current"
        secret
        autoComplete="current-password"
        value={current}
        onInput={setCurrent}
        error={wrong && !pause ? 'That is not the current admin password.' : undefined}
      />
      {chosen.fields}
      <DialogButtons>
        <Cancel onClick={onCancel} />
        <Button
          kind="primary"
          type="submit"
          busy={busy}
          disabledReason={
            pause ? availableAgain(pause.reopens) : current ? chosen.missing : 'Enter the current password.'
          }
        >
          Change password
        </Button>
      </DialogButtons>
    </form>
  )
}

type KeyProps = { connection: Connection }

/** The AWS user that has the backup key. Older settings blocks don't name it. */
const backupUser = ({ settingsBlock }: Connection): string =>
  JSON.parse(settingsBlock).user_names?.backup || 'rusticle-backup'

const Steps = ({ children }: { children: ComponentChildren }) => (
  <ol class="list-decimal pl-5 [&_pre]:mt-1.5 [&>li]:mt-2.5">{children}</ol>
)

const turnOff = (user: string, key: string) =>
  `aws iam update-access-key --user-name ${user} --access-key-id ${key} --status Inactive`

/** Without old, the user finds its ID first. */
export function DeleteOldKey({ connection, old }: KeyProps & { old?: string }) {
  const user = backupUser(connection)
  const key = old ?? "'<access key ID>'"
  return (
    <div class="[&>*+*]:mt-2">
      <p class="text-muted">
        Run the commands on your own computer with AWS admin credentials. Terraform made the user {user} but doesn’t
        manage its keys, so there is nothing to change in Terraform. If the old key was stolen and is still on, turn it
        off before anything else.
      </p>
      <Steps>
        {!old && (
          <li>
            List the keys. Rusticle uses <span class="type-data">{connection.keyId}</span>, so keep that one. If there
            is no other, there is nothing to delete.
            <CodeBlock>{`aws iam list-access-keys --user-name ${user}`}</CodeBlock>
          </li>
        )}
        <li>
          Run a plan, and wait until its backup has succeeded with the new key. A backup that began before you replaced
          the key still uses the old one.
        </li>
        <li>
          Turn the old key off. If something else still needs it, turn it on again with Active instead of Inactive.
          <CodeBlock>{turnOff(user, key)}</CodeBlock>
        </li>
        <li>
          Delete the old key. This can’t be undone.
          <CodeBlock>{`aws iam delete-access-key --user-name ${user} --access-key-id ${key}`}</CodeBlock>
        </li>
      </Steps>
    </div>
  )
}

export function ReplaceKey({
  connection,
  onReplaced,
  onSessionEnd,
}: KeyProps & { onReplaced: () => void; onSessionEnd: () => void }) {
  const [open, setOpen] = useState(false)
  const close = () => setOpen(false)
  return (
    <>
      <Button onClick={() => setOpen(true)}>Replace the backup key</Button>
      <Dialog open={open} title="Replace the backup key" onClose={close}>
        {open && ( // unmounted when closed, so that the secret doesn't stay and a test stops
          <KeyForm connection={connection} onReplaced={onReplaced} onClose={close} onSessionEnd={onSessionEnd} />
        )}
      </Dialog>
    </>
  )
}

function KeyForm({
  connection,
  onReplaced,
  onClose,
  onSessionEnd,
}: KeyProps & { onReplaced: () => void; onClose: () => void; onSessionEnd: () => void }) {
  const [old] = useState(connection.keyId) // the connection has the new one after the test
  const [form, setForm] = useState({ keyId: '', secretKey: '' })
  const { test, run, clear } = useConnectionTest('/api/connection/key', onSessionEnd)
  const { passed, refusal } = test
  const refused = refusal?.field
  useEffect(() => {
    if (refused) document.getElementById(refused)?.focus()
  }, [refused])
  useEffect(() => {
    if (passed) onReplaced()
    // oxlint-disable-next-line react/exhaustive-deps -- only once
  }, [passed])
  const user = backupUser(connection)
  if (passed && !test.busy)
    return (
      <>
        <ConnectionTest test={{ passed }} passed="The new key is saved, and Rusticle uses it from now on." />
        <h3>Delete the old key in AWS</h3>
        <DeleteOldKey connection={connection} old={old} />
        <DialogButtons>
          <Button kind="primary" onClick={onClose}>
            Close
          </Button>
        </DialogButtons>
      </>
    )
  const field = (name: keyof typeof form) => ({
    id: name,
    name,
    value: form[name],
    onInput: (value: string) => {
      setForm({ ...form, [name]: value })
      clear() // the result was about another key
    },
    error: refused === name ? refusal!.error : undefined,
  })
  return (
    <form
      class="flex flex-col gap-3.5"
      onSubmit={(e) => {
        e.preventDefault()
        run(form)
      }}
    >
      <Consequences>
        <li>Rusticle tests the new key before it replaces the old one. If the test fails, nothing changes.</li>
        <li>
          The old key keeps working in AWS until you delete it there. Delete it afterwards, so a copy of it is useless.
          Rusticle shows you how.
        </li>
        <li>A run that is going finishes with the old key. The next run uses the new one.</li>
      </Consequences>
      <Disclosure title="If the key was stolen, turn it off first">
        <Steps>
          <li>
            Turn the current key off at once, on your own computer with AWS admin credentials. Backups and alerts by
            email then fail until the new key is saved.
            <CodeBlock>{turnOff(user, old)}</CodeBlock>
          </li>
          <li>Create a new key, and test and save it here.</li>
          <li>
            Run the plans whose backups failed in the meantime. Rusticle doesn’t try those again before their next time.
          </li>
          <li>Delete the old key once you no longer need it to trace what happened.</li>
        </Steps>
        <p class="mt-2.5 text-muted">
          A thief can use a key to make temporary credentials, which can work for up to 36 hours after you turn it off.
          The rollback guide says how to stop those, and how to undo changes to your backups.
        </p>
        <Button
          kind="link"
          href="https://github.com/rioam2/rusticle-s3-glacier-backup/blob/main/docs/guides/roll-back-tampered-storage.md"
        >
          Open the rollback guide
        </Button>
      </Disclosure>
      <div>
        <p class="mb-1.5">
          Create the new key on your own computer with AWS admin credentials. AWS allows two keys at a time.
        </p>
        <CodeBlock>{`aws iam create-access-key --user-name ${user}`}</CodeBlock>
      </div>
      <fieldset class="flex min-w-0 flex-col gap-3.5" disabled={test.busy}>
        <legend class="sr-only">New backup key</legend>
        <TextField {...field('keyId')} label="New key ID" autoComplete="off" placeholder="AKIA…" />
        <TextField {...field('secretKey')} label="New key secret" secret autoComplete="off" />
      </fieldset>
      <ConnectionTest test={test} passed="" />
      <DialogButtons>
        <Button onClick={onClose}>Cancel</Button> {/* no autofocus: on a phone it would scroll past the text */}
        <Button
          kind="primary"
          type="submit"
          busy={test.busy}
          disabledReason={
            !form.keyId.trim() || !form.secretKey.trim()
              ? 'Enter both parts of the new key to test it.'
              : refused && 'Fix the new key to test it.'
          }
        >
          {test.busy ? 'Testing…' : 'Test and replace'}
        </Button>
      </DialogButtons>
    </form>
  )
}
