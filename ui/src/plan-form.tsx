import { useState } from 'preact/hooks'
import { Actions, Button, FolderPicker, Select, StorageClassChoice, TextField } from './controls'
import { Details, Panel } from './data'
import { StopContainers } from './docker'
import { Banner, ErrorSummary } from './feedback'
import { sentence, size } from './format'
import { Crumbs } from './frame'
import {
  beforeFirstUpload,
  classFacts,
  classOf,
  maxStopHours,
  type ApiClass,
  type Plan,
  type PlanSettings,
  type Sources,
} from './plan-data'
import { Columns, HowToMount, LargeFirstUpload, NotFound, NotRead, plansCrumb, Section, type PageProps } from './plans'
import { usePlans, useSavePlan, useSources, useSourceSize } from './queries'
import { chosenTime, days, firstRun, nightly, zoneNote } from './schedule'
import { NoAnswer } from './sign-in'
import { storageClasses, StorageClassName, type StorageClass } from './status'

const apiClasses = Object.entries(classOf) as [ApiClass, StorageClass][]

/** Creates a plan, or edits the one with this id. */
export function PlanForm({ id, now, onSessionEnd }: PageProps & { id?: number }) {
  const plans = usePlans()
  const sources = useSources()
  const plan = plans.data?.find((p) => p.id === id)
  if (id !== undefined && plans.data && !plan) return <NotFound what="plan" />
  if (plans.data && sources.data)
    return <Form plan={plan} plans={plans.data} sources={sources.data} now={now} onSessionEnd={onSessionEnd} />
  return (
    <>
      <h1>{id === undefined ? 'Create a plan' : 'Edit plan'}</h1>
      {plans.isError || sources.isError ? (
        <NotRead
          title="Could not load the form"
          onRetry={() => {
            plans.refetch()
            sources.refetch()
          }}
        />
      ) : (
        <p role="status">Reading your folders…</p>
      )}
    </>
  )
}

const list = (words: string[]) => words.join(', ').replace(/, ([^,]*)$/, ' and $1')

function Form({
  plan,
  plans,
  sources,
  now,
  onSessionEnd,
}: PageProps & { plan?: Plan; plans: Plan[]; sources: Sources }) {
  const [name, setName] = useState(plan?.name ?? '')
  const [chosen, setChosen] = useState(plan?.folders ?? [])
  const [exclusions, setExclusions] = useState(plan?.exclusions.join('\n') ?? '')
  const [storageClass, setStorageClass] = useState(plan && classOf[plan.storageClass])
  const [schedule, setSchedule] = useState(plan?.schedule ?? nightly)
  /** Undefined if it stops none. */
  const [containers, setContainers] = useState(plan?.containers.length ? plan.containers : undefined)
  const [runLate, setRunLate] = useState(plan?.runLate ?? false)
  const [stopHours, setStopHours] = useState(String(plan?.stopHours ?? 2))
  const hours = Number(stopHours)
  const hoursError =
    Number.isInteger(hours) && hours >= 1 && hours <= maxStopHours
      ? undefined
      : `Enter a whole number of hours from 1 to ${maxStopHours}.`
  const measured = !plan || beforeFirstUpload(plan)
  const { data: firstUpload, isError: notMeasured } = useSourceSize(measured ? chosen : [])
  const [helpOpen, setHelpOpen] = useState(false)
  const settings: Partial<PlanSettings> = {
    name,
    folders: chosen,
    exclusions: exclusions.split('\n'),
    storageClass: apiClasses.find(([, c]) => c === storageClass)?.[0],
    schedule,
    containers: containers ?? [],
    runLate,
    stopHours: containers && hours,
  }

  const save = useSavePlan(settings, onSessionEnd, plan?.id)
  const { errors = {}, missing, error, notStarted } = save.data ?? {}

  if (notStarted)
    return (
      <>
        <h1 class="wrap-anywhere">{name}</h1>
        <Banner
          tone="warn"
          title={`The plan was created, but its backup ${notStarted.reason ? 'did not start' : 'may not have started'}`}
          takeFocus
          actions={
            <Button kind="primary" href={`/plans/${notStarted.plan}`}>
              Open plan
            </Button>
          }
        >
          {notStarted.reason ? sentence(notStarted.reason) : 'Rusticle did not confirm it.'} Your stored backups are not
          affected. Open the plan and run it from there.
        </Banner>
      </>
    )

  const todo = [
    !name.trim() && 'enter a plan name',
    !chosen.length && 'pick a folder',
    !storageClass && 'choose a storage class',
    !schedule.time && 'enter a time',
    containers?.length === 0 && 'choose a container to stop',
    containers && hoursError && 'correct the longest time stopped',
  ].filter((t) => typeof t === 'string')
  const unchanged =
    plan &&
    name === plan.name &&
    exclusions === plan.exclusions.join('\n') &&
    schedule.day === plan.schedule.day &&
    schedule.time === plan.schedule.time &&
    chosen.length === plan.folders.length &&
    chosen.every((f) => plan.folders.includes(f)) &&
    (containers ?? []).toSorted().join() === plan.containers.toSorted().join() &&
    runLate === plan.runLate &&
    (!containers || hours === plan.stopHours)
  const reason = todo.length
    ? `${list(todo).replace(/^./, (c) => c.toUpperCase())} to continue.`
    : unchanged
      ? 'No changes yet.'
      : undefined

  const folders = [
    ...sources.folders.map((f) => ({ path: f.path, disabledReason: f.plan === plan?.id ? undefined : f.reason })),
    // A plan keeps a folder that is not mounted right now.
    ...(plan?.folders ?? [])
      .filter((path) => !sources.folders.some((f) => f.path === path))
      .map((path) => ({ path, note: 'Not mounted now' })),
  ]
  const used = plans[0] && classOf[plans[0].storageClass]
  const classReasons = Object.fromEntries(
    apiClasses.flatMap(([api, c]) =>
      used && c !== used
        ? [[c, 'Not available: all plans use the same class for now.']]
        : sources.classes.includes(api)
          ? []
          : [[c, 'Not available: the settings block has no repository for it.']],
    ),
  ) as Partial<Record<StorageClass, string>>
  const facts = storageClass && Object.fromEntries(classFacts[storageClass])
  const fields: [keyof PlanSettings, string][] = [
    ['name', 'plan-name'],
    ['folders', 'plan-folders'],
    ['exclusions', 'plan-exclusions'],
    ['storageClass', 'plan-class'],
    ['schedule', 'plan-time'],
    ['containers', 'plan-containers'],
    ['stopHours', 'plan-stop-hours'],
  ]
  const refused = fields.flatMap(([field, fieldId]) => (errors[field] ? [{ fieldId, message: errors[field] }] : []))
  const submit = (run: boolean) => save.mutate(run)
  const busy = (run: boolean) => save.isPending && save.variables === run

  return (
    <Columns
      aside={
        <aside aria-labelledby="summary">
          <h2 id="summary" class="type-overline mb-2 text-muted">
            This plan will
          </h2>
          <Details
            rows={[
              ['Back up', chosen.length ? chosen.join(', ') : 'Nothing yet'],
              ['To', storageClass ? <StorageClassName of={storageClass} /> : 'Not chosen yet'],
              ['When', chosenTime(schedule)],
              ...(facts
                ? (['Storage', 'Restore wait', 'Minimum charge'].map((f) => [f, facts[f]]) as [string, string][])
                : []),
              ...(measured && chosen.length
                ? ([
                    [
                      'First upload',
                      firstUpload !== undefined
                        ? `Up to ${size(firstUpload)}. Other plans wait while it runs.`
                        : notMeasured
                          ? 'The folders could not be measured'
                          : 'Measuring the folders…',
                    ],
                  ] as [string, string][])
                : []),
            ]}
          />
          <p class="type-caption mt-3 text-muted">
            Updates as you choose. Prices are estimates for N. Virginia, December 2026.
          </p>
        </aside>
      }
    >
      <Crumbs
        trail={[plansCrumb, ...(plan ? [{ name: plan.name, href: `/plans/${plan.id}` }] : [])]}
        here={plan ? 'Edit' : 'Create a plan'}
      />
      <h1 class="wrap-anywhere">{plan ? `Edit ${plan.name}` : 'Create a plan'}</h1>
      <p class="type-lead text-muted">
        {plan
          ? 'Changes apply from the next run. A run in progress keeps the settings it started with.'
          : 'A plan backs up some folders on a schedule to one storage class. You can add more plans later.'}
      </p>
      {refused.length > 0 && <ErrorSummary title="Nothing has been saved" errors={refused} />}
      <form
        class="flex flex-col gap-5"
        onSubmit={(e) => {
          e.preventDefault()
          if (!reason && !save.isPending) submit(!plan)
        }}
      >
        <Section title="Name">
          <TextField
            label="Plan name"
            id="plan-name"
            value={name}
            onInput={setName}
            placeholder="For example: Documents"
            autoComplete="off"
            hint="Shown in lists."
            error={errors.name}
          />
        </Section>
        <Section
          title="Folders"
          note="Pick from what you mounted under /source. A folder can belong to only one plan, so no file is stored twice."
        >
          {folders.length ? (
            <>
              <FolderPicker
                label="Folders to back up"
                id="plan-folders"
                folders={folders}
                chosen={chosen}
                onChange={setChosen}
                error={errors.folders}
              />
              <div class="flex flex-col items-start gap-2">
                <Button kind="link" expanded={helpOpen} onClick={() => setHelpOpen(!helpOpen)}>
                  Folder not listed? Show how to mount it
                </Button>
                {helpOpen && <HowToMount title="Folder not listed?" />}
              </div>
            </>
          ) : (
            <HowToMount title="No folders are mounted" />
          )}
        </Section>
        <Section title="Exclusions">
          <TextField
            label="Exclusions"
            id="plan-exclusions"
            multiline={4}
            value={exclusions}
            onInput={setExclusions}
            hint="One pattern per line, such as *.tmp or **/cache. Rusticle’s own cache is always excluded, and so is any folder that contains the file .rusticle-config-folder, including a copy of the config folder."
            error={errors.exclusions}
          />
        </Section>
        {plan ? (
          <Section title="Storage class">
            <Panel>
              <StorageClassName of={classOf[plan.storageClass]} />
              <p class="mt-1.5 text-muted">
                The class can’t be edited here, because changing it uploads everything again.
              </p>
            </Panel>
          </Section>
        ) : (
          <Section
            title="Storage class"
            note="Each class trades cost against restore wait. Nothing is preselected. Prices are estimates for N. Virginia, December 2026."
          >
            {used && (
              <Banner tone="info" title="One storage class for now">
                For now, all plans use the same storage class. Yours use {storageClasses[used].name}.
              </Banner>
            )}
            <StorageClassChoice
              id="plan-class"
              value={storageClass}
              facts={classFacts}
              disabledReasons={classReasons}
              onChange={setStorageClass}
              error={errors.storageClass}
            />
          </Section>
        )}
        <Section title="Schedule">
          <div class="grid items-start gap-3 desktop:grid-cols-3">
            <Select
              label="Repeats"
              value={schedule.day === null ? 'nightly' : 'weekly'}
              options={[
                { value: 'nightly', label: 'Nightly' },
                { value: 'weekly', label: 'Weekly' },
              ]}
              onChange={(repeats) => setSchedule({ ...schedule, day: repeats === 'weekly' ? 0 : null })}
            />
            {schedule.day !== null && (
              <Select
                label="Day"
                value={String(schedule.day)}
                options={days.map((label, day) => ({ value: String(day), label }))}
                onChange={(day) => setSchedule({ ...schedule, day: Number(day) })}
              />
            )}
            <TextField
              label="Time"
              id="plan-time"
              type="time"
              value={schedule.time}
              onInput={(time) => setSchedule({ ...schedule, time })}
              error={errors.schedule}
            />
          </div>
          <p class="text-muted">
            {zoneNote(now)}
            {now && schedule.time && ` Next backup: ${firstRun(schedule, now)}.`}
          </p>
        </Section>
        <Section title="Stop containers">
          <StopContainers
            id="plan-containers"
            chosen={containers}
            onChange={setContainers}
            runLate={runLate}
            onRunLate={setRunLate}
            stopHours={stopHours}
            onStopHours={setStopHours}
            hoursError={hoursError ?? errors.stopHours}
            error={errors.containers}
          />
        </Section>
        <div class="flex flex-col gap-4 border-t border-line pt-5">
          <LargeFirstUpload bytes={firstUpload} />
          {save.isError && <NoAnswer />}
          {error && !save.isPending && (
            <Banner tone="danger" title={`Could not ${plan ? 'save' : 'create'} the plan`} takeFocus>
              {sentence(error)} Nothing was changed, and your stored backups are not affected. Correct that, then try
              again.
            </Banner>
          )}
          {missing && !save.isPending && (
            <Banner
              tone="danger"
              title={`Could not ${plan ? 'save' : 'create'} the plan: ${missing} is missing`}
              takeFocus
              actions={
                <Button icon="refresh" onClick={() => submit(save.variables!)}>
                  Try again
                </Button>
              }
            >
              The folder was there a moment ago but is not mounted now. Nothing was changed, and your stored backups are
              not affected. Check the mount in your Compose file or Unraid template, then try again.
            </Banner>
          )}
          <Actions>
            {plan ? (
              <Button kind="primary" type="submit" busy={save.isPending} disabledReason={reason}>
                {save.isPending ? 'Saving…' : 'Save changes'}
              </Button>
            ) : (
              <>
                <Button kind="primary" icon="run" type="submit" busy={busy(true)} disabledBy={reason && 'plan-todo'}>
                  {busy(true) ? 'Saving…' : 'Create plan and run it now'}
                </Button>
                <Button busy={busy(false)} disabledBy={reason && 'plan-todo'} onClick={() => submit(false)}>
                  {busy(false) ? 'Saving…' : 'Create plan'}
                </Button>
                {reason && (
                  <span id="plan-todo" class="self-center text-muted">
                    {reason}
                  </span>
                )}
              </>
            )}
            <Button kind="link" href={plan ? `/plans/${plan.id}` : '/plans'}>
              Cancel
            </Button>
          </Actions>
        </div>
      </form>
    </Columns>
  )
}
