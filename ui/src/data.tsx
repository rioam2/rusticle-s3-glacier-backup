import type { ComponentChildren } from 'preact'
import { useLayoutEffect, useRef } from 'preact/hooks'
import { Button } from './controls'
import { Icon, type IconName } from './icons'
import { StatusChip, StorageClassName, type Status, type StorageClass } from './status'

export function Panel({ children }: { children: ComponentChildren }) {
  return <div class="rounded-control border border-line bg-surface p-5">{children}</div>
}

/** One part of a section, ruled off from the one above. */
export const Part = ({ title, children }: { title: string; children: ComponentChildren }) => (
  <div class="mt-5 border-t border-line pt-4">
    <h3 class="type-button mb-2">{title}</h3>
    {children}
  </div>
)

/** Text to copy, such as a command. */
export const CodeBlock = ({ children }: { children: string }) => (
  <pre class="type-data rounded-control border border-line bg-ground px-3 py-2.5 wrap-anywhere whitespace-pre-wrap text-muted">
    {children}
  </pre>
)

/** Native, so that it works by keyboard and is announced. */
export const Disclosure = ({ title, children }: { title: string; children: ComponentChildren }) => (
  <details>
    <summary class="type-label cursor-pointer py-3">{title}</summary>
    {children}
  </details>
)

/** One plan, run or snapshot in a ruled list. margin is the note in the left column. */
export function LedgerEntry({
  margin,
  title,
  status,
  meta,
  action,
  children,
}: {
  margin: ComponentChildren
  title: ComponentChildren
  status?: ComponentChildren
  meta?: ComponentChildren
  /** Below the text. */
  action?: ComponentChildren
  children?: ComponentChildren
}) {
  return (
    <article class="grid gap-x-5 gap-y-1 border-t border-line py-5 desktop:grid-cols-[132px_minmax(0,1fr)]">
      <div class="type-data pt-[3px] text-muted">{margin}</div>
      <div>
        <div class="flex flex-wrap items-center gap-x-2.5 gap-y-2">
          <h3 class="mr-1.5">{title}</h3>
          {status}
          <span class="flex flex-wrap items-center gap-x-2.5 gap-y-2 desktop:ml-auto">{meta}</span>
        </div>
        {children && <p class="mt-2 text-muted [&_strong]:text-danger">{children}</p>}
        {action && <div class="mt-3 flex flex-col items-start gap-3 empty:hidden">{action}</div>}
      </div>
    </article>
  )
}

/** Scrolls sideways in its own box when it is too wide. */
export function Table({ label, columns, children }: { label: string; columns: string[]; children: ComponentChildren }) {
  return (
    <section
      class="relative overflow-x-auto rounded-control border border-line bg-surface"
      aria-label={label}
      // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- so that the keyboard can scroll it
      tabIndex={0}
    >
      <table class="w-full min-w-[760px] tabular-nums [&_td]:h-13 [&_td]:px-3.5 [&_td]:py-2">
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c} class="type-overline px-3.5 py-2.5 text-left text-muted" scope="col">
                {c}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </section>
  )
}

/** The first cell holds the link, and the whole row can be clicked. */
export function Row({
  href,
  name,
  selected,
  children,
}: {
  href: string
  name: string
  selected?: boolean
  children: ComponentChildren
}) {
  return (
    <tr class={`relative border-t border-line transition-fast hover:bg-raised ${selected ? 'bg-raised' : ''}`}>
      <td class={selected ? 'font-semibold shadow-[inset_2px_0_var(--color-action)]' : undefined}>
        <a
          class="outline-none after:absolute after:inset-0 focus-visible:after:focus-ring focus-visible:after:-outline-offset-2"
          href={href}
          aria-current={selected ? 'true' : undefined}
        >
          {name}
        </a>
      </td>
      {children}
    </tr>
  )
}

export function EmptyState({
  icon = 'list',
  title,
  children,
  action,
}: {
  icon?: IconName
  title: string
  children: ComponentChildren
  action?: ComponentChildren
}) {
  return (
    <Panel>
      <div class="flex flex-col items-center gap-2 py-3 text-center">
        <Icon name={icon} size={28} class="text-action" />
        <h2>{title}</h2>
        <p class="mb-1.5 max-w-[420px] text-muted">{children}</p>
        {action}
      </div>
    </Panel>
  )
}

/** Without a percentage it shows stripes, and end should say how long it has taken. */
export function Progress({
  label,
  percent,
  end,
  note,
}: {
  label: string
  percent?: number
  end?: string
  note?: string
}) {
  const known = percent !== undefined
  return (
    <div>
      <div class="mb-1.5 flex justify-between gap-3">
        <span class="type-data">{label}</span>
        <b>{known ? `${percent}%` : end}</b>
      </div>
      <div
        class="h-2.5 overflow-hidden rounded-control bg-line"
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        aria-valuetext={known ? undefined : 'Progress unknown'}
      >
        <div
          class={`h-full ${known ? 'bg-info transition-value' : 'stripes'}`}
          style={{ width: known ? `${percent}%` : '100%' }}
        />
      </div>
      {/* Announced at each tenth, because every change would be too much to listen to. */}
      <span class="sr-only" role="status">
        {known && `${Math.floor(percent / 10) * 10}% done`}
      </span>
      {note && <p class="type-caption mt-1.5 text-muted">{note}</p>}
    </div>
  )
}

/** Steps before current are done. When current equals the number of steps, all are. */
export function Stepper({
  label,
  steps,
  current,
  icon = 'play',
  ended,
}: {
  label: string
  steps: string[]
  current: number
  icon?: IconName
  /** Set if it ended at the current step. */
  ended?: 'failed' | 'cancelled'
}) {
  const now = { failed: 'text-danger', cancelled: 'text-muted' }
  return (
    <div>
      <ol class="flex flex-wrap gap-x-4 gap-y-1.5 max-desktop:hidden" aria-label={label}>
        {steps.map((step, i) => (
          <li
            key={step}
            class={`flex items-center gap-1.5 ${i < current ? 'text-ok' : i === current ? `font-semibold ${ended ? now[ended] : 'text-info'}` : 'text-muted'}`}
            aria-current={i === current ? 'step' : undefined}
          >
            {i <= current ? (
              <Icon
                name={i < current ? 'check' : ended ? ({ failed: 'cross', cancelled: 'slash' } as const)[ended] : icon}
              />
            ) : (
              <span class="m-px size-3.5 rounded-full border border-field" />
            )}
            {step}
            {i < current && <span class="sr-only">, done</span>}
            {i === current && ended && <span class="sr-only">, {ended} here</span>}
          </li>
        ))}
      </ol>
      <p class="text-muted desktop:hidden">
        Step {Math.min(current + 1, steps.length)} of {steps.length}: {steps[Math.min(current, steps.length - 1)]}
        {ended && `, ${ended} here`}
      </p>
      <span class="sr-only" role="status">
        {ended
          ? `It ${ended === 'failed' ? 'failed' : 'was cancelled'} at: ${steps[current]}`
          : current < steps.length
            ? `Now: ${steps[current]}`
            : 'All steps done'}
      </span>
    </div>
  )
}

/** Ruled rows of [name, value]. */
export function Details({ rows }: { rows: [string, ComponentChildren][] }) {
  return (
    <dl>
      {rows.map(([name, value]) => (
        <div
          key={name}
          class="grid grid-cols-[minmax(100px,160px)_minmax(0,1fr)] gap-3 border-line py-2 not-first:border-t"
        >
          <dt class="text-muted">{name}</dt>
          <dd class="wrap-anywhere">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

const checks = {
  passed: { icon: 'check', look: 'text-ok', word: 'Passed' },
  checking: { icon: 'play', look: 'text-info', word: 'Checking…' },
  waiting: { icon: 'unknown', look: '', word: 'Waiting' },
  failed: { icon: 'cross', look: 'text-danger', word: 'Failed' },
  notRun: { icon: 'unknown', look: '', word: 'Not run' },
} as const

export type CheckItem = { name: string; state: keyof typeof checks; detail?: string }

export function Checklist({ label, items }: { label: string; items: CheckItem[] }) {
  return (
    <ul aria-label={label} aria-live="polite">
      {items.map(({ name, state, detail }) => {
        const { icon, look, word } = checks[state]
        return (
          <li key={name} class="flex min-h-10 gap-x-2.5 border-t border-line py-2">
            <Icon name={icon} size={18} class={`mt-px ${look}`} />
            <div class="min-w-0 flex-1 wrap-anywhere">
              {name}
              {detail && <p class={state === 'failed' ? 'text-danger' : 'text-muted'}>{detail}</p>}
            </div>
            <span class={state === 'failed' ? 'font-semibold text-danger' : 'text-muted'}>{word}</span>
          </li>
        )
      })}
    </ul>
  )
}

const logTones = { warn: 'text-warn', error: 'text-danger' }

export type LogLine = { time: string; text: string; level?: 'warn' | 'error' }

/** Starts at the end, and stays there while lines are added unless the reader scrolled away. */
export function Log({ label, lines }: { label: string; lines: LogLine[] }) {
  const boxRef = useRef<HTMLElement>(null)
  const atEndRef = useRef(true)
  useLayoutEffect(() => {
    if (atEndRef.current) boxRef.current!.scrollTop = boxRef.current!.scrollHeight
  }, [lines])
  return (
    <section
      ref={boxRef}
      onScroll={({ currentTarget: e }) => {
        atEndRef.current = e.scrollHeight - e.scrollTop - e.clientHeight < 8
      }}
      class="type-data max-h-[480px] overflow-auto rounded-control border border-line bg-ground p-3"
      aria-label={label}
      // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- so that the keyboard can scroll it
      tabIndex={0}
    >
      {lines.map(({ time, text, level }, i) => (
        <div key={i} class={`flex gap-3 ${level ? logTones[level] : ''}`}>
          <span class="flex-none text-muted">{time}</span>
          <span class="min-w-0 wrap-anywhere">
            {level && `${level.toUpperCase()} `}
            {text}
          </span>
        </div>
      ))}
    </section>
  )
}

const shares: Record<StorageClass, string> = { instant: 'bg-action', flexible: 'bg-share-2', deep: 'bg-share-3' }

/** Shares of a total by storage class. size is the text for bytes. */
export function SplitBar({ parts }: { parts: { of: StorageClass; bytes: number; size: string }[] }) {
  return (
    <div>
      <div class="mb-2 flex h-2.5 gap-0.5" aria-hidden="true">
        {parts.map((p) => (
          <span key={p.of} class={`min-w-0.5 ${shares[p.of]}`} style={{ flexGrow: p.bytes }} />
        ))}
      </div>
      <dl>
        {parts.map((p) => (
          <div key={p.of} class="flex justify-between py-0.5">
            <dt class="flex items-center gap-2">
              <span class={`size-2.5 ${shares[p.of]}`} />
              <StorageClassName of={p.of} />
            </dt>
            <dd class="type-data">{p.size}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}

/** A number read from AWS. The last known value stays on screen whatever happens. */
export function RemoteValue({
  label,
  value,
  state,
  date,
  problem,
  onRefresh,
}: {
  label: string
  value?: string
  state: Extract<Status, 'current' | 'stale' | 'refreshing' | 'unavailable'>
  /** When the value was read. */
  date?: string
  /** What went wrong and whether stored data is safe. Only when unavailable. */
  problem?: string
  onRefresh?: () => void
}) {
  const detail =
    date &&
    { current: undefined, stale: `from ${date}`, refreshing: undefined, unavailable: `last known ${date}` }[state]
  return (
    <div class="flex flex-col items-start gap-2">
      <p class="type-overline text-muted">{label}</p>
      <p class="type-title font-mono font-normal">{value ?? 'Unknown'}</p>
      <p role="status">
        <StatusChip status={state} detail={detail} />
      </p>
      {problem && <p class="type-caption text-muted">{problem}</p>}
      {state !== 'current' && (
        <Button icon="refresh" busy={state === 'refreshing'} onClick={onRefresh}>
          {{ stale: 'Refresh from AWS', refreshing: 'Refreshing', unavailable: 'Try again' }[state]}
        </Button>
      )}
    </div>
  )
}
