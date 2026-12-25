import { useQuery } from '@tanstack/preact-query'
import { useEffect, useState } from 'preact/hooks'
import { Actions, Button, Checkbox, TextField } from './controls'
import { Details, Panel } from './data'
import { Banner, Dialog } from './feedback'
import { Icon } from './icons'
import { useAttempts } from './session'
import { AccountName, availableAgain, NoAnswer, Paused } from './sign-in'

const fileName = 'rusticle-recovery-kit.txt'

async function save(res: Response) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(await res.blob())
  link.download = fileName
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 60_000) // some browsers read it only after the click
}

async function copy(text: string) {
  if (navigator.clipboard) return navigator.clipboard.writeText(text)
  // Over plain HTTP, browsers offer only this older way.
  const focused = document.activeElement as HTMLElement | null
  const area = document.createElement('textarea')
  area.value = text
  document.body.append(area)
  area.select()
  const copied = document.execCommand('copy')
  area.remove()
  focused?.focus()
  if (!copied) throw new Error('copy: refused')
}

const Done = ({ children }: { children: string }) => (
  <span class="inline-flex items-center gap-1.5 text-ok">
    <Icon name="check" />
    {children}
  </span>
)

/** The step of setup that shows the repository password. onStale asks the service again how far setup is. */
export function KitForm({
  onBack,
  onConfirmed,
  onStale,
}: {
  onBack: () => void
  onConfirmed: () => void
  onStale: () => void
}) {
  const {
    data: password,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['repository-password'],
    queryFn: async (): Promise<string> => {
      const res = await fetch('/api/repository-password', { method: 'POST', signal: AbortSignal.timeout(10_000) })
      if (res.status === 401 || res.status === 409) {
        onStale() // the session is over, or setup was finished in another tab
        return ''
      }
      if (!res.ok) throw new Error(`repository password: ${res.status}`)
      return (await res.json()).password
    },
    refetchOnWindowFocus: false,
  })
  const download = useAttempts()
  const confirm = useAttempts()
  const [copied, setCopied] = useState<'yes' | 'failed'>()
  const [kit, setKit] = useState<string>() // the ID of the downloaded one
  const downloaded = kit !== undefined
  const [saved, setSaved] = useState(false)
  const [outdated, setOutdated] = useState(false)
  if (!password)
    return isError ? (
      <Banner
        tone="danger"
        title="The repository password could not be read"
        takeFocus
        actions={<Button onClick={() => refetch()}>Try again</Button>}
      >
        Nothing was changed. Check that the container is running and read its log.
      </Banner>
    ) : (
      <p role="status">Reading the repository password…</p>
    )
  return (
    <form
      class="flex flex-col gap-4"
      onSubmit={async (e) => {
        e.preventDefault()
        const result = await confirm.attempt('/api/recovery-kit/confirmation', { kit: kit! })
        if (result === 'right') onConfirmed()
        if (result === 'conflict') {
          // Another tab connected again since.
          setOutdated(true)
          setKit(undefined)
          setSaved(false)
        }
        if (result === 'signedOut') onStale()
      }}
    >
      <Banner tone="warn" title="Without this password nobody can recover your data">
        Not you, not Rusticle, not AWS. Keep the kit on another computer or in a password manager, but not in one that
        runs on this NAS. You can download it again later after entering the admin password.
      </Banner>
      <Panel>
        <TextField
          label="Repository password (generated)"
          secret
          readOnly
          autoComplete="off"
          value={password}
          hint="Rusticle generated a strong password so you do not choose a weak one. It encrypts every repository."
        />
        <div class="mt-3 flex flex-wrap items-center gap-3">
          <Button
            onClick={() =>
              copy(password).then(
                () => setCopied('yes'),
                () => setCopied('failed'),
              )
            }
          >
            Copy password
          </Button>
          <span role="status">
            {copied === 'yes' && <Done>Copied</Done>}
            {copied === 'failed' && 'The browser refused. Show the password and copy it by hand.'}
          </span>
        </div>
      </Panel>
      <Panel>
        <h2 class="type-button mb-1">Recovery kit</h2>
        <Details
          rows={[
            [
              'Holds',
              'Repository password, settings block, and restore instructions for every storage class, including unused ones',
            ],
            ['Does not hold', 'Any AWS key'],
          ]}
        />
        <div class="mt-3 flex flex-wrap items-center gap-3">
          <Button
            icon="download"
            busy={download.busy}
            onClick={async () => {
              const result = await download.attempt('/api/recovery-kit', {}, async (res) => {
                await save(res)
                setKit(res.headers.get('Rusticle-Kit') ?? '')
              })
              if (result === 'right') setOutdated(false)
              if (result === 'signedOut' || result === 'conflict') onStale()
            }}
          >
            {downloaded ? 'Download again' : 'Download recovery kit'}
          </Button>
          <span role="status">{downloaded && <Done>Downloaded just now</Done>}</span>
        </div>
      </Panel>
      {(download.failed || confirm.failed) && <NoAnswer />}
      {outdated && (
        <Banner tone="warn" title="This kit is outdated" takeFocus>
          The connection to AWS was changed after you downloaded it. Download the kit again, and delete the old one.
        </Banner>
      )}
      <Checkbox checked={saved} onChange={setSaved} disabledReason={downloaded ? undefined : 'Download the kit first.'}>
        I saved the recovery kit somewhere other than this NAS
      </Checkbox>
      <div class="mt-2 border-t border-line pt-5">
        <Actions>
          <Button
            kind="primary"
            type="submit"
            busy={confirm.busy}
            disabledReason={
              !downloaded
                ? 'Download the kit and confirm you saved it.'
                : !saved
                  ? 'Confirm that you saved the kit to finish.'
                  : undefined
            }
          >
            Finish setup
          </Button>
          <Button onClick={onBack}>Back</Button>
        </Actions>
      </div>
    </form>
  )
}

/** Downloads the kit again, once setup is finished. */
export function KitDownload({ onSessionEnd }: { onSessionEnd: () => void }) {
  const [open, setOpen] = useState(false)
  const [downloaded, setDownloaded] = useState(false)
  return (
    <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
      <Button
        icon="download"
        onClick={() => {
          setDownloaded(false)
          setOpen(true)
        }}
      >
        Download the recovery kit
      </Button>
      <span class="text-muted" role="status">
        {downloaded ? <Done>Downloaded just now</Done> : 'You will be asked for the admin password first.'}
      </span>
      <Dialog open={open} title="Download the recovery kit" onClose={() => setOpen(false)}>
        {open && ( // unmounted when closed, so that the password doesn't stay
          <DownloadForm
            onCancel={() => setOpen(false)}
            onDone={() => {
              setDownloaded(true)
              setOpen(false)
            }}
            onSessionEnd={onSessionEnd}
          />
        )}
      </Dialog>
    </div>
  )
}

function DownloadForm({
  onCancel,
  onDone,
  onSessionEnd,
}: {
  onCancel: () => void
  onDone: () => void
  onSessionEnd: () => void
}) {
  const [password, setPassword] = useState('')
  const [wrong, setWrong] = useState(0)
  const { busy, failed, pause, attempt } = useAttempts()
  useEffect(() => {
    if (wrong) document.getElementById('kit-password')?.focus()
  }, [wrong])
  return (
    <form
      class="flex flex-col gap-3.5"
      onSubmit={async (e) => {
        e.preventDefault()
        const result = await attempt('/api/recovery-kit', { password }, save)
        if (result === 'right') onDone()
        if (result === 'wrong') setWrong(wrong + 1)
        if (result === 'signedOut') onSessionEnd()
      }}
    >
      <ul class="border-b border-line text-muted [&>li]:border-t [&>li]:border-line [&>li]:py-2.5">
        <li>
          It holds the repository password. With it and an AWS key that can read your data, anyone can restore
          everything.
        </li>
        <li>It holds no AWS keys.</li>
        <li>Keep it somewhere other than this NAS. A NAS that is lost cannot give it back.</li>
      </ul>
      {pause ? (
        <Paused
          what="Downloading"
          wrong="passwords"
          minutes={pause.minutes}
          safe="Backups keep running while you wait, and nothing has changed."
        />
      ) : (
        failed && <NoAnswer />
      )}
      <AccountName />
      <TextField
        id="kit-password"
        label="Admin password"
        name="password"
        secret
        autoComplete="current-password"
        value={password}
        onInput={setPassword}
        error={wrong && !pause ? 'That is not the admin password. After a few wrong tries you must wait.' : undefined}
      />
      <div class="flex flex-wrap justify-end gap-3 border-t border-line pt-4">
        <Button
          // oxlint-disable-next-line jsx-a11y/no-autofocus -- a dialog has to take the focus, and this is the safe choice
          autoFocus
          onClick={onCancel}
        >
          Cancel
        </Button>
        <Button
          kind="primary"
          icon="download"
          type="submit"
          busy={busy}
          disabledReason={pause ? availableAgain(pause.reopens) : password ? undefined : 'Enter the admin password.'}
        >
          Download the recovery kit
        </Button>
      </div>
    </form>
  )
}
