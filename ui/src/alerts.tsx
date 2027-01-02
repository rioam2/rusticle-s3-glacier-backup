import { useState } from 'preact/hooks'
import type { ComponentChildren } from 'preact'
import { Actions, Button, TextField } from './controls'
import { Part } from './data'
import { Banner, ConfirmDialog, Unread } from './feedback'
import { count, hours, when } from './format'
import { Icon } from './icons'
import { maxRetries } from './plan-data'
import { useAlerts, useConnection, useSaveWebhook, useTestAlert, type AlertChannel } from './queries'
import { NoAnswer } from './sign-in'
import { MetaChip, StatusChip } from './status'

const resultNames: Partial<Record<string, string>> = { failed: 'failed run', interrupted: 'interrupted run' }

/** What a channel did with the latest alerts. */
function ChannelStatus({ channel, children }: { channel: AlertChannel; children?: ComponentChildren }) {
  const { acceptedAt, failures, lastFailure } = channel
  return (
    <div class="flex flex-col gap-3">
      <div class="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <StatusChip status={failures ? 'notAccepted' : acceptedAt ? 'accepted' : 'noAlertYet'} />
        <span class="type-caption text-muted">
          {children} {acceptedAt && `Last accepted ${when(acceptedAt * 1000)}.`}
        </span>
      </div>
      {lastFailure && (
        <Banner
          tone="danger"
          title={`${count(failures, 'alert')} could not be delivered`}
          actions={<Button href={`/runs/${lastFailure.run}`}>Open the run</Button>}
        >
          Your stored backups are not affected. The latest alert, about the{' '}
          {resultNames[lastFailure.result] ?? 'run with warnings'} of {lastFailure.plan}, was not accepted on{' '}
          {when(lastFailure.at * 1000)}: {lastFailure.problem} Then send a test alert. Rusticle also tries again by
          itself for 3 days.
        </Banner>
      )}
    </div>
  )
}

/** problem says what to do too. It is empty if the channel accepted the test alert, and undefined if there was none. */
const TestResult = ({ problem, to, arrived }: { problem?: string; to: string; arrived: string }) => (
  <p role="status" class={`mt-2.5 flex gap-1.5 empty:hidden ${problem ? 'text-danger' : 'text-info'}`}>
    {problem !== undefined && (
      <>
        <Icon name={problem ? 'cross' : 'check'} class="mt-[3px]" />
        <span class="min-w-0 wrap-anywhere">
          {problem ? `Test alert not accepted: ${problem}` : `Test alert accepted by ${to}. ${arrived}`}
        </span>
      </>
    )}
  </p>
)

export function AlertSettings({ onSessionEnd }: { onSessionEnd: () => void }) {
  const { data: alerts, isError, refetch } = useAlerts()
  const { data: connection } = useConnection()
  const save = useSaveWebhook(onSessionEnd)
  const test = useTestAlert(onSessionEnd)
  const [address, setAddress] = useState('')
  const [removing, setRemoving] = useState(false)
  const unread = isError && <Unread title="The alert settings could not be read" onRetry={refetch} />
  if (!alerts) return unread || <p role="status">Reading the alert settings…</p>
  const { install, email, webhook } = alerts
  const missedBackupHours = connection?.limits.missedBackupHours.values?.[0]
  const results = test.isPending ? undefined : test.data
  return (
    <form
      onSubmit={async (e) => {
        e.preventDefault()
        test.reset()
        if ((await save.mutateAsync(address).catch(() => '')) === undefined) setAddress('')
      }}
    >
      {unread}
      <p class="mt-1.5 text-muted">
        Where Rusticle tells you something needs you. Email goes through AWS. A webhook is optional.
      </p>
      <Part title="Email">
        <ChannelStatus channel={email}>
          Sent through the alert topic in your AWS account. Who receives them is set in AWS.
        </ChannelStatus>
        <TestResult
          problem={results?.email}
          to="AWS"
          arrived="Check that it arrived: Rusticle can’t see your inbox. If it didn’t, look in the spam folder, and for the email in which AWS asks you to confirm the address."
        />
      </Part>
      <Part title="Webhook">
        {webhook && <ChannelStatus channel={webhook} />}
        <div class={`flex max-w-[460px] flex-col items-start gap-3 ${webhook ? 'mt-3' : ''}`}>
          <TextField
            label="Webhook address"
            secret
            autoComplete="off"
            placeholder={webhook ? '••••••••••••••' : 'https://'}
            hint={`${webhook ? 'Enter another address to replace it.' : 'Optional.'} Stored encrypted and never shown again after saving.`}
            value={address}
            onInput={(value) => {
              setAddress(value)
              save.reset()
            }}
            error={save.data}
          />
          {webhook && (
            <Button kind="danger" onClick={() => setRemoving(true)}>
              Remove the webhook
            </Button>
          )}
        </div>
        <TestResult problem={results?.webhook} to="the webhook" arrived="Check that it arrived where you read it." />
        <div class="mt-1.5 -ml-2">
          <Button kind="link" href="https://github.com/rioam2/rusticle-s3-glacier-backup#alerts-from-rusticle">
            What the webhook gets
          </Button>
        </div>
      </Part>
      <Part title="What is sent">
        <div class="flex flex-wrap gap-2">
          <MetaChip>Failed run</MetaChip>
          <MetaChip>Run with warnings</MetaChip>
          <MetaChip>Interrupted run</MetaChip>
          <MetaChip>Stalled run</MetaChip>
          <MetaChip>Late plan</MetaChip>
          <MetaChip>Container restart failed</MetaChip>
          <MetaChip>AWS alarm off or address not confirmed</MetaChip>
          <MetaChip>Settings copy not saved</MetaChip>
          <MetaChip>Database not writable</MetaChip>
        </div>
        <p class="mt-2 text-muted">
          A failed backup is tried again up to {maxRetries} times, and the alert is sent when that didn’t help. Every
          plan is checked on its own, so a healthy plan never hides a broken one. A problem that goes on is sent again
          after 3 days at the earliest, but a late plan, an AWS alarm that is off or a settings copy that is not saved
          only once. Alerts call this install <b class="wrap-anywhere">{install}</b>, which is the container’s host
          name.
        </p>
      </Part>
      <Part title="When the whole NAS goes quiet">
        <p class="text-muted">
          Rusticle can’t send alerts then, but AWS can: its missed-backup alarm emails you when no snapshot arrives from
          any plan within {missedBackupHours ? <b class="text-text">{hours(missedBackupHours)}</b> : 'its window'}. It
          is off until you turn it on in Terraform, and it doesn’t notice when only one plan stops.
        </p>
      </Part>
      <div class="mt-5 flex flex-col gap-3 border-t border-line pt-4">
        {(save.isError || test.isError) && <NoAnswer />}
        <Actions>
          <Button
            busy={test.isPending}
            onClick={() => test.mutate()}
            disabledReason={address ? 'Save the webhook to test it.' : undefined}
          >
            {test.isPending ? 'Sending…' : 'Send a test alert'}
          </Button>
          <Button
            kind="primary"
            type="submit"
            busy={save.isPending}
            disabledReason={address ? undefined : 'No changes to the webhook.'}
          >
            Save
          </Button>
        </Actions>
        <p role="status" class="text-muted empty:hidden">
          {save.isSuccess &&
            save.data === undefined &&
            !address &&
            (webhook ? 'Webhook saved. Send a test alert to try it.' : 'Webhook removed.')}
        </p>
      </div>
      <ConfirmDialog
        open={removing}
        title="Remove the webhook?"
        consequences={[
          ['Alerts', 'They only go to your AWS email from now on.'],
          ['The address', 'Rusticle forgets it. To use the webhook again, you need the address.'],
        ]}
        keep="Keep the webhook"
        action="Remove the webhook"
        onClose={() => setRemoving(false)}
        onConfirm={() => {
          setRemoving(false)
          test.reset()
          save.mutate(null)
        }}
      />
    </form>
  )
}
