import { useState } from 'preact/hooks'
import { Button } from './controls'
import { Banner, ConfirmDialog } from './feedback'
import { sentence } from './format'
import type { Plan, Run } from './plan-data'
import { useChangeRun } from './queries'
import { NoAnswer } from './sign-in'

/** What a user can decide about files that went missing. Only the plan's newest run or snapshot offers it. */
export function MissingFiles({
  run,
  plan,
  disabledReason,
  onAllowEmpty,
  onSessionEnd,
}: {
  run: Run
  plan?: Plan
  /** Why the plan can't be started now. */
  disabledReason?: string
  /** Starts the plan although a folder is empty. */
  onAllowEmpty: () => void
  onSessionEnd: () => void
}) {
  if (plan?.drop === run.id) return <ConfirmDrop run={run.id} onSessionEnd={onSessionEnd} />
  if (run.foundEmpty && plan?.runs[0].id === run.id)
    return <AllowEmpty disabledReason={disabledReason} onConfirm={onAllowEmpty} />
  return null
}

function AllowEmpty({ disabledReason, onConfirm }: { disabledReason?: string; onConfirm: () => void }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button kind="danger" disabledReason={disabledReason} onClick={() => setOpen(true)}>
        Back up anyway
      </Button>
      <ConfirmDialog
        open={open}
        title="Back up although a folder is empty?"
        consequences={[
          ['This backup', 'Its snapshot will have no files from the empty folder.'],
          ['Stored backups', 'They are not affected.'],
          [
            'After that',
            'This counts for one run. If the backup fails, the next try stops again while the folder is empty.',
          ],
          ['If a disk is missing', 'Don’t back up. Mount it, then run the plan again.'],
        ]}
        keep="Don’t back up"
        action="Back up anyway"
        onClose={() => setOpen(false)}
        onConfirm={() => {
          setOpen(false)
          onConfirm()
        }}
      />
    </>
  )
}

function ConfirmDrop({ run, onSessionEnd }: { run: number; onSessionEnd: () => void }) {
  const [open, setOpen] = useState(false)
  const {
    mutate,
    data: refusal,
    isPending,
    isError,
  } = useChangeRun(`/api/runs/${run}/confirm-drop`, 'POST', onSessionEnd)
  return (
    <div class="flex flex-col items-start gap-3">
      {isError && <NoAnswer />}
      {refusal && (
        <Banner tone="info" title="Nothing was confirmed" takeFocus>
          {sentence(refusal)}
        </Banner>
      )}
      <Button kind="danger" busy={isPending} onClick={() => setOpen(true)}>
        Confirm the drop
      </Button>
      <ConfirmDialog
        open={open}
        title="Confirm that these files are gone?"
        consequences={[
          ['Next backups', 'They are compared with this one, so the missing files are not reported again.'],
          ['Retention', 'It may remove older snapshots of this plan again, including those that have the files.'],
          ['Stored backups', 'Confirming removes nothing by itself.'],
          ['If a disk is missing', 'Don’t confirm. Mount it, then run the plan again.'],
        ]}
        keep="Keep retention stopped"
        action="Confirm the drop"
        onClose={() => setOpen(false)}
        onConfirm={() => {
          setOpen(false)
          mutate()
        }}
      />
    </div>
  )
}
