// Every shared component in every state, with made-up data. Open /components.html.
// Add ?frame=lost, ?frame=setup or ?frame=quiet for the frame's other states.
import { render, type ComponentChildren } from 'preact'
import { useState } from 'preact/hooks'
import './base.css'
import {
  Actions,
  Button,
  Checkbox,
  FolderPicker,
  Radio,
  Segmented,
  Select,
  StorageClassChoice,
  Switch,
  TextField,
} from './controls'
import {
  Checklist,
  CodeBlock,
  Details,
  Disclosure,
  EmptyState,
  LedgerEntry,
  Log,
  Panel,
  Progress,
  RemoteValue,
  Row,
  SplitBar,
  Stepper,
  Table,
} from './data'
import { Banner, ConfirmDialog, ErrorSummary } from './feedback'
import { Frame, Tabs, type AttentionItem, type RunningItem } from './frame'
import { classFacts } from './plan-data'
import { HowToMount } from './plans'
import { CountBadge, MetaChip, StatusChip, StorageClassName, type StorageClass } from './status'

const frame = new URLSearchParams(location.search).get('frame')
const names = ['Overview', 'Runs', 'Plans', 'Snapshots', 'Storage', 'Settings']
const sections = names.map((name) => ({
  name,
  href: '#' + name.toLowerCase(),
  blocked: frame === 'setup' && name !== 'Overview' && name !== 'Settings',
}))
const attention: AttentionItem[] = [
  {
    title: 'Photos: backup failed',
    text: 'Source folder missing. Stored data is safe. Mount the folder and run the plan again.',
    action: { label: 'Open plan', href: '#plans' },
  },
]
const running: RunningItem[] = [
  {
    title: 'Restore from Photos',
    status: 'thawing',
    summary: 'Restore · Photos · thawing 58%',
    progress: '1,864 of 3,212 packs readable',
    percent: 58,
    estimate: 'Ready about 14:00 on Sunday (estimate)',
    href: '#runs',
  },
]
const restoreSteps = ['Estimating', 'Restore key', 'Thawing', 'Downloading', 'Finished']
const thawSpeeds = [
  { value: 'standard', label: 'Standard · about 12 h' },
  { value: 'bulk', label: 'Bulk · about 48 h' },
]
const schedules = ['Hourly', 'Nightly', 'Weekly', 'Custom'].map((s) => ({ value: s, label: s }))
function Part({ title, children }: { title: string; children: ComponentChildren }) {
  return (
    <section class="flex flex-col gap-4 border-t border-line py-6">
      <h2>{title}</h2>
      {children}
    </section>
  )
}

function Buttons() {
  const [helpOpen, setHelpOpen] = useState(false)
  return (
    <Part title="Buttons">
      {(['primary', 'secondary', 'danger', 'dangerFinal', 'link'] as const).map((kind) => (
        <Actions key={kind}>
          <Button kind={kind} icon={kind === 'primary' ? 'run' : undefined}>
            {kind.startsWith('danger') ? 'Delete snapshot' : 'Run now'}
          </Button>
          <Button kind={kind} busy>
            Busy
          </Button>
        </Actions>
      ))}
      <Button kind="primary" disabledReason="Already queued behind the Appdata backup. It will start by itself.">
        Run now
      </Button>
      <Actions>
        <Button kind="primary" disabledBy="shared-reason">
          Create plan and run it now
        </Button>
        <Button disabledBy="shared-reason">Create plan</Button>
        <span id="shared-reason" class="self-center text-muted">
          Enter a plan name to continue.
        </span>
      </Actions>
      <Button kind="link" expanded={helpOpen} onClick={() => setHelpOpen(!helpOpen)}>
        {helpOpen ? 'Hide the help' : 'Show the help'}
      </Button>
    </Part>
  )
}

function Fields() {
  const [name, setName] = useState('Photos')
  const [schedule, setSchedule] = useState('Nightly')
  return (
    <Part title="Text fields and select">
      <div class="grid grid-cols-[repeat(auto-fit,minmax(min(280px,100%),1fr))] items-start gap-5">
        <TextField label="Plan name" value={name} onInput={setName} />
        <TextField label="New plan name" value="" placeholder="For example: Documents" />
        <TextField
          label="Restore folder"
          value="/restore"
          disabledReason="Set by your Compose file or Unraid template. Change it there and restart."
        />
        <TextField
          label="Second plan name"
          value="Photos"
          error="A plan called Photos already exists. Choose a different name."
        />
        <TextField
          label="Upload speed limit"
          value="8"
          unit="MB/s"
          hint="Applies from the next run. Leave empty for no limit."
        />
        <TextField label="Admin password" value="" secret autoComplete="new-password" hint="At least 12 characters." />
        <TextField
          label="Secret access key"
          value="not a real key"
          secret
          autoComplete="off"
          error="AWS rejected this key. Check that you pasted the restore key, not the backup key."
        />
        <TextField
          label="Exclusions"
          value={'*.tmp\n**/cache/**'}
          multiline={3}
          hint="One pattern per line. Rusticle’s own cache is excluded for you."
        />
        <Select label="Schedule" value={schedule} options={schedules} onChange={setSchedule} />
        <TextField label="Time" type="time" value="02:00" />
      </div>
    </Part>
  )
}

function Choices() {
  const [exclude, setExclude] = useState(true)
  const [keep, setKeep] = useState(true)
  const [maintenance, setMaintenance] = useState(true)
  const [speed, setSpeed] = useState('standard')
  const [storageClass, setStorageClass] = useState<StorageClass>()
  const [folders, setFolders] = useState(['/source/appdata'])
  return (
    <>
      <Part title="Checkbox, radio and switch">
        <div class="flex flex-wrap items-start gap-x-5 gap-y-4">
          <Checkbox checked={exclude} onChange={setExclude}>
            Exclude *.tmp
          </Checkbox>
          <Checkbox checked={false} disabledReason="Choose a folder first.">
            Exclude caches
          </Checkbox>
          <Radio name="keep" checked={keep} onChange={() => setKeep(true)}>
            Keep snapshots
          </Radio>
          <Radio name="keep" checked={!keep} onChange={() => setKeep(false)}>
            Delete snapshots
          </Radio>
          <Switch checked={maintenance} onChange={setMaintenance}>
            Maintenance
          </Switch>
        </div>
      </Part>
      <Part title="Storage class choice">
        <StorageClassChoice value={storageClass} facts={classFacts} onChange={setStorageClass} />
        <StorageClassChoice
          facts={classFacts}
          disabledReasons={{ instant: 'Not available: all plans use the same class for now.' }}
          error="Choose a storage class."
        />
        <Button kind="primary" disabledReason={storageClass ? undefined : 'Choose a storage class to continue.'}>
          Continue
        </Button>
      </Part>
      <Part title="Segmented control and tabs">
        <Segmented label="Thaw speed" value={speed} options={thawSpeeds} onChange={setSpeed} />
        <Tabs
          label="Plan"
          current="Snapshots"
          items={['Snapshots', 'History', 'Size'].map((name) => ({ name, href: '#' + name.toLowerCase() }))}
        />
      </Part>
      <Part title="Folder picker">
        <FolderPicker
          label="Folders to back up"
          chosen={folders}
          onChange={setFolders}
          folders={[
            { path: '/source/appdata', size: '412 GB' },
            { path: '/source/photos', size: '1.84 TB' },
            { path: '/source/documents', size: '38 GB' },
            { path: '/source/music', disabledReason: 'Already in plan Music. A folder belongs to one plan.' },
          ]}
        />
        <HowToMount title="Folder not listed?" />
        <FolderPicker
          label="Folders with a problem"
          chosen={['/source/music']}
          folders={[{ path: '/source/music', note: 'Not mounted now' }]}
          error="/source/music goes through a link. Pick the folder that it leads to."
        />
      </Part>
    </>
  )
}

function Statuses() {
  return (
    <Part title="Status, chips and badges">
      <div class="flex flex-wrap items-start gap-x-5 gap-y-4">
        <StatusChip status="queued" />
        <StatusChip status="running" detail="42%" />
        <StatusChip status="thawing" />
        <StatusChip status="stalled" detail="1 h" />
        <StatusChip status="succeeded" />
        <StatusChip status="succeededWithWarnings" />
        <StatusChip status="failed" />
        <StatusChip status="cancelled" />
        <StatusChip status="skipped" />
        <StatusChip status="interrupted" />
      </div>
      <div class="flex flex-wrap items-start gap-x-5 gap-y-4">
        <StatusChip status="healthy" />
        <StatusChip status="onTimeWithWarnings" />
        <StatusChip status="late" detail="13 days" />
        <StatusChip status="waiting" detail="Appdata backup" />
        <StatusChip status="disabled" />
        <StatusChip status="noBackupYet" />
      </div>
      <div class="flex flex-wrap items-start gap-x-5 gap-y-4">
        <StatusChip status="accepted" />
        <StatusChip status="notAccepted" />
        <StatusChip status="noAlertYet" />
        <StatusChip status="copySaved" />
        <StatusChip status="copyBehind" />
        <StatusChip status="copyFailed" />
      </div>
      <div class="flex flex-wrap items-start gap-x-5 gap-y-4">
        <StatusChip status="current" />
        <StatusChip status="stale" detail="from 16 Dec 06:00" />
        <StatusChip status="refreshing" />
        <StatusChip status="unavailable" />
      </div>
      <div class="flex flex-wrap items-start gap-x-5 gap-y-4">
        <MetaChip>
          <StorageClassName of="instant" />
        </MetaChip>
        <MetaChip>
          <StorageClassName of="flexible" />
        </MetaChip>
        <MetaChip>
          <StorageClassName of="deep" />
        </MetaChip>
        <MetaChip>Nightly at 02:00</MetaChip>
        <CountBadge>1</CountBadge>
      </div>
    </Part>
  )
}

function Data() {
  return (
    <>
      <Part title="Ledger entry">
        <LedgerEntry
          margin={
            <>
              Last run
              <br />
              Sun 13 Dec 04:00
            </>
          }
          title="Photos"
          status={<StatusChip status="late" detail="13 days" />}
          meta={
            <>
              <MetaChip>
                <StorageClassName of="deep" />
              </MetaChip>
              <MetaChip>Weekly, Sunday 04:00</MetaChip>
              <MetaChip>1.84 TB stored</MetaChip>
            </>
          }
        >
          <strong>Failed: source folder /source/photos is missing.</strong> Your stored backups are safe. Next attempt
          Sun 20 Dec 04:00.
        </LedgerEntry>
      </Part>
      <Part title="Table">
        <Table label="Runs" columns={['Started', 'Plan', 'Kind', 'Took', 'Result', 'Added']}>
          <Row href="#run-1" name="Sat 19 Dec 02:00">
            <td>Appdata</td>
            <td>Backup</td>
            <td>38 min</td>
            <td>
              <StatusChip status="succeeded" />
            </td>
            <td>1.2 GB</td>
          </Row>
          <Row href="#run-2" name="Fri 18 Dec 20:40" selected>
            <td>Photos</td>
            <td>Restore</td>
            <td>in progress</td>
            <td>
              <StatusChip status="running" detail="thawing" />
            </td>
            <td>n/a</td>
          </Row>
          <Row href="#run-3" name="Sun 13 Dec 04:00">
            <td>Photos</td>
            <td>Backup</td>
            <td>1 min</td>
            <td>
              <StatusChip status="failed" />
            </td>
            <td>0 B</td>
          </Row>
          <Row href="#run-4" name="Sat 12 Dec 02:00">
            <td>Appdata</td>
            <td>Backup</td>
            <td>41 min</td>
            <td>
              <StatusChip status="succeededWithWarnings" />
            </td>
            <td>0.9 GB</td>
          </Row>
        </Table>
      </Part>
      <Part title="Empty state">
        <EmptyState title="No runs yet" action={<Button kind="primary">Create a plan</Button>}>
          Runs appear here after the first backup. Set up a plan, then run it now to protect your data straight away.
        </EmptyState>
      </Part>
      <Part title="Checklist">
        <Checklist
          label="Connection checks"
          items={[
            { name: 'Reach the repository on AWS', state: 'passed' },
            { name: 'Check the backup key is limited', state: 'checking' },
            {
              name: 'Confirm it cannot read archived data',
              state: 'failed',
              detail: 'This key can read archived data, so it is not the backup key.',
            },
            { name: 'Confirm the repositories are new and empty', state: 'waiting' },
            { name: 'A check after a failed one', state: 'notRun' },
          ]}
        />
      </Part>
      <Part title="Log">
        <Log
          label="Run log"
          lines={[
            { time: '18:09:02', text: 'snapshot of Sun 6 Dec 04:07 selected' },
            {
              time: '18:09:41',
              text: 'could not read /source/photos/2019/IMG_0042.CR2: permission denied',
              level: 'warn',
            },
            { time: '18:10:12', text: 'thaw requested for 3,212 packs' },
            { time: '18:12:30', text: 'pack 3a9f…c1 is not readable yet, will check again in 10 min', level: 'error' },
          ]}
        />
      </Part>
      <Part title="Split bar">
        <SplitBar
          parts={[
            { of: 'instant', bytes: 412e9, size: '412 GB' },
            { of: 'flexible', bytes: 300e9, size: '300 GB' },
            { of: 'deep', bytes: 1.84e12, size: '1.84 TB' },
          ]}
        />
      </Part>
    </>
  )
}

function Banners() {
  return (
    <Part title="Banners">
      <Banner tone="ok" title="Connection works">
        Rusticle can reach all three repositories.
      </Banner>
      <Banner tone="info" title="A restore is waiting for AWS">
        Thawing 3,212 packs. Backups keep running. You will be notified when it is ready.
      </Banner>
      <Banner tone="warn" title="Run finished with warnings" actions={<Button>See the log</Button>}>
        3 files could not be read. They are not in this snapshot. See the log for their names.
      </Banner>
      <Banner
        tone="danger"
        title="Photos backup failed"
        actions={
          <>
            <Button kind="primary">Open plan</Button>
            <Button>See failed run</Button>
          </>
        }
      >
        The source folder /source/photos is missing, so nothing was copied. Your stored backups are safe. Mount the
        folder, then run the plan again.
      </Banner>
      <Banner tone="warn" title="You were signed out" actions={<Button kind="primary">Sign in</Button>}>
        Your session ended after 12 hours with no activity. Nothing running on the server was stopped. Sign in to carry
        on where you were.
      </Banner>
    </Part>
  )
}

function FormWithErrors() {
  const [refused, setRefused] = useState(false)
  const message = 'Enter a plan name.'
  return (
    <Part title="Form with errors">
      {refused && <ErrorSummary title="The plan was not saved" errors={[{ fieldId: 'example-plan', message }]} />}
      <TextField id="example-plan" label="Required plan name" value="" error={refused ? message : undefined} />
      <Actions>
        <Button kind="primary" onClick={() => setRefused(true)}>
          Save plan
        </Button>
      </Actions>
    </Part>
  )
}

function Patterns() {
  const [confirming, setConfirming] = useState(false)
  return (
    <>
      <Part title="Destructive confirmation">
        <Actions>
          <Button kind="danger" onClick={() => setConfirming(true)}>
            Delete snapshot
          </Button>
          <Button kind="danger" disabledReason="Protected snapshots cannot be deleted. Lift the protection first.">
            Delete protected snapshot
          </Button>
        </Actions>
        <ConfirmDialog
          open={confirming}
          title="Delete the Photos snapshot of Sun 6 Dec 04:07?"
          keep="Keep snapshot"
          action="Delete snapshot"
          note="This cannot be undone from Rusticle."
          onClose={() => setConfirming(false)}
          onConfirm={() => setConfirming(false)}
          consequences={[
            ['What it removes', 'This snapshot from your history. Other snapshots keep any data they share.'],
            [
              'What AWS keeps',
              'The data stays on AWS and stays billed until its lock ends and the 90 day recovery window has passed: about 14 Jun 2027 (estimate).',
            ],
            ['Savings', 'None until then. Deleting does not reduce your next bill.'],
            [
              'Alarm',
              'This is likely to trip the AWS mass-deletion alarm within a day and you will get an email. That is expected.',
            ],
          ]}
        />
      </Part>
      <Part title="Cost and wait estimate">
        <Panel>
          <Details
            rows={[
              ['Retrieval', '$3.10'],
              ['Data transfer out', '$10.40'],
              ['Estimated total', <b key="total">About $14.20</b>],
              ['Wait before download', 'About 12 hours'],
              ['Space needed', '412 GB. 1.2 TB is free in /restore.'],
            ]}
          />
        </Panel>
        <p class="type-caption text-muted">Estimate, not a quote. Prices are placeholders dated 1 Dec 2026.</p>
      </Part>
      <Part title="Commands to copy">
        <CodeBlock>aws iam list-access-keys --user-name rusticle-backup</CodeBlock>
        <Disclosure title="Something only some people need">
          <CodeBlock>docker compose exec rusticle rusticle reset-password</CodeBlock>
        </Disclosure>
      </Part>
      <Part title="Long-running progress">
        <div class="grid grid-cols-[repeat(auto-fit,minmax(min(280px,100%),1fr))] items-start gap-5">
          <Panel>
            <div class="flex flex-col gap-4">
              <div class="flex items-center justify-between gap-2">
                <b>Restore from Photos</b>
                <StatusChip status="thawing" />
              </div>
              <Stepper label="Restore steps" steps={restoreSteps} current={2} icon="droplet" />
              <Progress label="1,864 of 3,212 packs readable" percent={58} />
              <Details
                rows={[
                  ['Estimated ready', 'Sun 20 Dec, about 14:00 (estimate)'],
                  ['Started', 'Fri 18 Dec 20:40'],
                ]}
              />
            </div>
          </Panel>
          <Panel>
            <div class="flex flex-col gap-4">
              <div class="flex items-center justify-between gap-2">
                <b>Opening snapshot</b>
                <StatusChip status="running" />
              </div>
              <Progress
                label="412,000 files read"
                end="1 h 12 min"
                note="Total not known yet, so no percentage. First opening only."
              />
            </div>
          </Panel>
        </div>
      </Part>
      <Part title="Secret entry">
        <Panel>
          <div class="flex flex-col gap-4">
            <h3>Enter the restore key</h3>
            <p>Create it in AWS for this restore only, and delete it afterwards.</p>
            <TextField label="Access key ID" value="AKIA...EXAMPLE" autoComplete="off" />
            <TextField label="Restore secret access key" value="" secret autoComplete="off" />
            <Banner tone="info" title="Held in memory only">
              Rusticle never writes this key to disk or logs. If the container restarts, you are asked for it again when
              it is next needed. After the restore, delete the key in AWS.
            </Banner>
            <Banner tone="warn" title="This page uses plain HTTP">
              Anyone on your network could read what you type here. Use it only on a network you trust, or put Rusticle
              behind HTTPS.
            </Banner>
            <Actions>
              <Button kind="primary">Start thawing</Button>
              <Button>Back</Button>
            </Actions>
          </div>
        </Panel>
      </Part>
      <Part title="Stale and unavailable data">
        <div class="grid grid-cols-[repeat(auto-fit,minmax(min(280px,100%),1fr))] items-start gap-5">
          <Panel>
            <RemoteValue label="Billed by AWS" value="2.41 TB" state="stale" date="16 Dec 06:00" />
          </Panel>
          <Panel>
            <RemoteValue label="Billed by AWS" value="2.41 TB" state="refreshing" />
          </Panel>
          <Panel>
            <RemoteValue
              label="Billed by AWS"
              value="2.41 TB"
              state="unavailable"
              date="16 Dec"
              problem="AWS could not be reached. Your stored data is not affected."
            />
          </Panel>
        </div>
      </Part>
    </>
  )
}

render(
  <Frame
    sections={sections}
    current="Overview"
    attention={frame === 'quiet' ? [] : attention}
    running={frame ? [] : running}
    lostAt={frame === 'lost' ? new Date() : undefined}
    onSignOut={() => {}}
  >
    <h1>Components</h1>
    <p class="type-lead mt-2 mb-6 text-muted">
      Every shared component in its states. All names, dates and prices are made up.
    </p>
    <Buttons />
    <Fields />
    <Choices />
    <Statuses />
    <Data />
    <Banners />
    <FormWithErrors />
    <Patterns />
  </Frame>,
  document.getElementById('app')!,
)
