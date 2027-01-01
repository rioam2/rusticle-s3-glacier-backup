import { useState } from 'preact/hooks'
import { Button } from './controls'
import { Banner, ConfirmDialog } from './feedback'
import { sentence } from './format'
import { useChangeRun } from './queries'
import { NoAnswer } from './sign-in'

/** Asks before it cancels a running backup. next says when its plan runs again. */
export function CancelRun({
  run,
  next,
  cancelling,
  onSessionEnd,
}: {
  run: number
  next?: string
  /** It was cancelled, and rustic has not stopped yet. */
  cancelling?: boolean
  onSessionEnd: () => void
}) {
  const [open, setOpen] = useState(false)
  const { mutate, data: refusal, isPending, isError } = useChangeRun(`/api/runs/${run}/cancel`, 'POST', onSessionEnd)
  const busy = cancelling || isPending
  return (
    <div class="flex flex-col items-start gap-3">
      {isError && <NoAnswer />}
      {refusal && <Refusal reason={refusal} />}
      <Button kind="danger" busy={busy} onClick={() => setOpen(true)}>
        {busy ? 'Cancelling…' : 'Cancel run'}
      </Button>
      <ConfirmDialog
        open={open}
        title="Cancel this backup?"
        consequences={[
          ['This backup', 'It stops without a new snapshot.'],
          [
            'Already uploaded',
            'It stays on AWS, and the next backup uses it. Only about the last 5 minutes may be sent again.',
          ],
          ['Stored backups', 'They are not affected.'],
          ['After that', `Rusticle doesn’t try this backup again by itself. ${next ?? ''}`],
        ]}
        keep="Keep waiting"
        action="Cancel run"
        onClose={() => setOpen(false)}
        onConfirm={() => {
          setOpen(false)
          mutate()
        }}
      />
    </div>
  )
}

/** Takes a plan out of the queue. Nothing has started, so there is nothing to confirm. */
export function LeaveQueue({ plan, onSessionEnd }: { plan: number; onSessionEnd: () => void }) {
  const { mutate, data: refusal, isPending, isError } = useChangeRun(`/api/plans/${plan}/queue`, 'DELETE', onSessionEnd)
  return (
    <div class="flex flex-col items-start gap-3">
      {isError && <NoAnswer />}
      {refusal && <Refusal reason={refusal} />}
      <Button busy={isPending} onClick={() => mutate()}>
        Cancel run
      </Button>
    </div>
  )
}

const Refusal = ({ reason }: { reason: string }) => (
  <Banner tone="info" title="Nothing was cancelled" takeFocus>
    {sentence(reason)} Your stored backups are not affected.
  </Banner>
)
