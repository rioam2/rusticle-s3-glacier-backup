import { useState } from 'preact/hooks'
import { Actions, Button, Switch, TextField } from './controls'
import { Part } from './data'
import { Banner, Unread } from './feedback'
import { usePlans, useSaveUploadLimit, useUploadLimit } from './queries'
import { zoneNote } from './schedule'
import { NoAnswer } from './sign-in'

const fastest = 10_000

export function BackupSettings({ now, onSessionEnd }: { now?: string; onSessionEnd: () => void }) {
  const { data: saved, isError, refetch } = useUploadLimit()
  const { data: plans } = usePlans()
  const save = useSaveUploadLimit(onSessionEnd)
  /** What was typed, or undefined without changes. */
  const [edit, setEdit] = useState<{ on: boolean; speed: string }>()
  const unread = isError && <Unread title="The backup settings could not be read" onRetry={refetch} />
  if (saved === undefined) return unread || <p role="status">Reading the backup settings…</p>
  const { on, speed } = edit ?? { on: saved !== null, speed: String(saved ?? '') }
  const change = (to: Partial<{ on: boolean; speed: string }>) => {
    save.reset()
    setEdit({ on, speed, ...to })
  }
  const mbit = on ? Number(speed) : null
  const error =
    mbit === null || (speed.trim() && Number.isInteger(mbit) && mbit > 0 && mbit <= fastest)
      ? undefined
      : speed.trim() && mbit > fastest
        ? `Enter at most ${fastest.toLocaleString()}, or turn the limit off.`
        : speed.trim() && mbit > 0
          ? 'Enter a whole number.'
          : 'Enter a speed above 0, or turn the limit off.'
  const unchanged = mbit === saved
  const waiting = plans?.filter((p) => p.queuedAt).map((p) => p.name)
  const isRunning = plans?.some((p) => p.runs[0]?.result === 'running')
  return (
    <form
      onSubmit={async (e) => {
        e.preventDefault()
        if ((await save.mutateAsync(mbit).catch(() => '')) === undefined) setEdit(undefined)
      }}
    >
      {unread}
      <p class="mt-1.5 max-w-[700px] text-muted">
        Settings that apply to every plan. Each plan has its own folders, schedule and storage class on its plan page.
      </p>
      <Part title="Upload speed">
        <Switch checked={on} onChange={(value) => change({ on: value })}>
          Limit upload speed
        </Switch>
        {on ? (
          <div class="mt-2 max-w-[260px]">
            <TextField
              label="Speed limit"
              unit="Mbit/s"
              hint="One limit for the whole install. Applies from the next run."
              value={speed}
              onInput={(value) => change({ speed: value })}
              // An empty field that was just turned on is not a mistake yet.
              error={speed || !edit || saved !== null ? error : undefined}
            />
          </div>
        ) : (
          <p class="text-muted">A first upload can use all of your upload bandwidth.</p>
        )}
      </Part>
      <Part title="Time zone">
        <p class="text-muted">{zoneNote(now)} It is set by TZ in the container, and every schedule uses it.</p>
      </Part>
      <div class="mt-5 flex flex-col gap-3 border-t border-line pt-4">
        {save.isError && <NoAnswer />}
        {save.data && (
          <Banner tone="danger" title="The limit was not saved" takeFocus>
            {save.data} Your stored backups are not affected.
          </Banner>
        )}
        {save.isSuccess && save.data === undefined && !edit && (
          <Banner tone="ok" title="Saved">
            {saved === null
              ? 'Uploads are not limited anymore.'
              : `The upload limit is ${saved.toLocaleString()} Mbit/s.`}{' '}
            It applies from the next run.
            {!!waiting?.length && ` What waits now will use it: ${waiting.join(', ')}.`}
            {isRunning && ' The backup that is running doesn’t change.'}
          </Banner>
        )}
        <Actions>
          <Button
            kind="primary"
            type="submit"
            busy={save.isPending}
            disabledReason={unchanged ? 'No changes to save.' : error && 'Fix the speed first.'}
          >
            Save
          </Button>
          {!!edit && !unchanged && (
            <Button
              kind="link"
              onClick={() => {
                save.reset()
                setEdit(undefined)
              }}
            >
              Discard changes
            </Button>
          )}
          {!unchanged && !error && <span class="flex items-center text-muted">Unsaved changes in this section.</span>}
        </Actions>
      </div>
    </form>
  )
}
