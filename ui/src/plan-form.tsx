import { useMutation, useQuery, useQueryClient } from '@tanstack/preact-query'
import type { ComponentChildren } from 'preact'
import { useState } from 'preact/hooks'
import { Actions, Button, FolderPicker, StorageClassChoice, TextField } from './controls'
import { Details, Panel } from './data'
import { Banner, ErrorSummary } from './feedback'
import {
  classFacts,
  classOf,
  Columns,
  Crumbs,
  NotFound,
  NotRead,
  plansKey,
  read,
  usePlans,
  type PageProps,
  type Plan,
  type PlanSettings,
} from './plans'
import { NoAnswer } from './sign-in'
import { storageClasses, StorageClassName, type StorageClass } from './status'

type Sources = { folders: { path: string; plan: number; reason: string }[]; classes: string[] }
type Field = 'name' | 'folders' | 'exclusions' | 'storageClass'
type Answer = { errors?: Partial<Record<Field, string>>; missing?: string; notStarted?: number }

const Part = ({ title, note, children }: { title: string; note?: string; children: ComponentChildren }) => (
  <section class="flex flex-col gap-3 border-t border-line pt-5 pb-1">
    <h2>{title}</h2>
    {note && <p class="text-muted">{note}</p>}
    {children}
  </section>
)

const HowToMount = ({ title }: { title: string }) => (
  <Banner tone="info" title={title}>
    Mount it read-only under /source in your Compose file or Unraid template, then restart Rusticle. For example:{' '}
    <code>/mnt/user/photos:/source/photos:ro</code>
  </Banner>
)

/** Creates a plan, or edits the one with this id. */
export function PlanForm({ id, onSessionEnd }: PageProps & { id?: number }) {
  const plans = usePlans()
  const sources = useQuery({ queryKey: ['sources'], queryFn: () => read<Sources>('/api/sources').then((a) => a!) })
  const plan = plans.data?.find((p) => p.id === id)
  if (id !== undefined && plans.data && !plan) return <NotFound what="plan" />
  if (plans.data && sources.data)
    return <Form plan={plan} plans={plans.data} sources={sources.data} onSessionEnd={onSessionEnd} />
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

function Form({ plan, plans, sources, onSessionEnd }: PageProps & { plan?: Plan; plans: Plan[]; sources: Sources }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(plan?.name ?? '')
  const [chosen, setChosen] = useState(plan?.folders ?? [])
  const [exclusions, setExclusions] = useState(plan?.exclusions.join('\n') ?? '')
  const [storageClass, setStorageClass] = useState(plan && classOf[plan.storageClass])
  const [helpOpen, setHelpOpen] = useState(false)
  const apiClass = Object.keys(classOf).find((c) => classOf[c] === storageClass) ?? ''
  const settings: PlanSettings = { name, folders: chosen, exclusions: exclusions.split('\n'), storageClass: apiClass }

  const save = useMutation({
    mutationFn: async (run: boolean): Promise<Answer> => {
      const send = (path: string, method: string, body?: PlanSettings) =>
        fetch(path, { method, body: JSON.stringify(body), signal: AbortSignal.timeout(15_000) })
      const res = await send(plan ? `/api/plans/${plan.id}` : '/api/plans', plan ? 'PUT' : 'POST', settings)
      if (res.status === 401) {
        onSessionEnd()
        return {}
      }
      if (res.status === 400) return res.json()
      if (!res.ok) throw new Error(`save the plan: ${res.status}`)
      const saved = plan?.id ?? (await res.json()).id
      if (run) {
        // The plan exists from here on, so whatever happens, it must not be created again.
        const started = await send(`/api/plans/${saved}/runs`, 'POST').catch(() => undefined)
        if (started?.status !== 201) return { notStarted: saved }
        location.href = `/runs/${(await started.json()).id}`
        return {}
      }
      location.href = `/plans/${saved}`
      return {}
    },
    onSettled: () => {
      // Another tab may have used a folder or the name. The form keeps what was typed.
      queryClient.invalidateQueries({ queryKey: plansKey })
      queryClient.invalidateQueries({ queryKey: ['sources'] })
    },
  })
  const { errors = {}, missing, notStarted } = save.data ?? {}

  if (notStarted)
    return (
      <>
        <h1 class="wrap-anywhere">{name}</h1>
        <Banner
          tone="warn"
          title="The plan was created, but its backup did not start"
          takeFocus
          actions={
            <Button kind="primary" href={`/plans/${notStarted}`}>
              Open plan
            </Button>
          }
        >
          Another backup may be running, and they run one at a time. Your stored backups are not affected. Open the plan
          and run it from there.
        </Banner>
      </>
    )

  const todo = [
    !name.trim() && 'enter a plan name',
    !chosen.length && 'pick a folder',
    !storageClass && 'choose a storage class',
  ].filter((t) => typeof t === 'string')
  const unchanged =
    plan &&
    name === plan.name &&
    exclusions === plan.exclusions.join('\n') &&
    chosen.length === plan.folders.length &&
    chosen.every((f) => plan.folders.includes(f))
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
    Object.entries(classOf).flatMap(([api, c]) =>
      used && c !== used
        ? [[c, 'Not available: all plans use the same class for now.']]
        : sources.classes.includes(api)
          ? []
          : [[c, 'Not available: the settings block has no repository for it.']],
    ),
  ) as Partial<Record<StorageClass, string>>
  const facts = storageClass && Object.fromEntries(classFacts[storageClass])
  const fields: [Field, string][] = [
    ['name', 'plan-name'],
    ['folders', 'plan-folders'],
    ['exclusions', 'plan-exclusions'],
    ['storageClass', 'plan-class'],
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
              ...(facts
                ? (['Storage', 'Restore wait', 'Minimum charge'].map((f) => [f, facts[f]]) as [string, string][])
                : []),
            ]}
          />
          <p class="type-caption mt-3 text-muted">
            Updates as you choose. Prices are estimates for N. Virginia, December 2026.
          </p>
        </aside>
      }
    >
      <Crumbs>
        {plan && (
          <>
            <a
              class="inline-flex min-h-touch items-center wrap-anywhere text-muted underline underline-offset-3"
              href={`/plans/${plan.id}`}
            >
              {plan.name}
            </a>
            <span class="text-muted" aria-hidden="true">
              /
            </span>
          </>
        )}
        <span>{plan ? 'Edit' : 'Create a plan'}</span>
      </Crumbs>
      <h1 class="wrap-anywhere">{plan ? `Edit ${plan.name}` : 'Create a plan'}</h1>
      <p class="type-lead text-muted">
        {plan
          ? 'Changes apply from the next run. A run in progress keeps the settings it started with.'
          : 'A plan backs up some folders to one storage class. You can add more plans later.'}
      </p>
      {refused.length > 0 && <ErrorSummary title="Nothing has been saved" errors={refused} />}
      <form
        class="flex flex-col gap-5"
        onSubmit={(e) => {
          e.preventDefault()
          if (!reason && !save.isPending) submit(!plan)
        }}
      >
        <Part title="Name">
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
        </Part>
        <Part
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
        </Part>
        <Part title="Exclusions">
          <TextField
            label="Exclusions"
            id="plan-exclusions"
            multiline={4}
            value={exclusions}
            onInput={setExclusions}
            hint="One pattern per line, such as *.tmp or **/cache. Rusticle’s own cache is always excluded, you don’t need to add it."
            error={errors.exclusions}
          />
        </Part>
        {plan ? (
          <Part title="Storage class">
            <Panel>
              <StorageClassName of={classOf[plan.storageClass]} />
              <p class="mt-1.5 text-muted">
                The class can’t be edited here, because changing it uploads everything again.
              </p>
            </Panel>
          </Part>
        ) : (
          <Part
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
          </Part>
        )}
        <div class="flex flex-col gap-4 border-t border-line pt-5">
          {save.isError && <NoAnswer />}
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
              The folder was there a moment ago but is not mounted now. Nothing was created and nothing was changed.
              Check the mount in your Compose file or Unraid template, then try again.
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
