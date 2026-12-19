import type { ComponentChildren } from 'preact'
import { Button } from './controls'
import css from './data.module.css'
import { Icon, type IconName } from './icons'
import { StatusChip, StorageClassName, type Status, type StorageClass } from './status'

export function Panel({ children }: { children: ComponentChildren }) {
  return <div class={css.panel}>{children}</div>
}

/** One plan, run or snapshot in a ruled list. margin is the note in the left column. */
export function LedgerEntry({ margin, title, status, meta, children }: {
  margin: ComponentChildren; title: string; status?: ComponentChildren; meta?: ComponentChildren; children?: ComponentChildren
}) {
  return (
    <article class={css.ledger}>
      <div class={css.margin}>{margin}</div>
      <div>
        <div class={css.ledgerHead}><h3>{title}</h3>{status}<span class={css.ledgerMeta}>{meta}</span></div>
        {children && <p>{children}</p>}
      </div>
    </article>
  )
}

/** Scrolls sideways in its own box when it is too wide. */
export function Table({ label, columns, children }: { label: string; columns: string[]; children: ComponentChildren }) {
  return (
    <div class={css.tableBox} role="region" aria-label={label} tabIndex={0}>
      <table>
        <thead><tr>{columns.map((c) => <th key={c} scope="col">{c}</th>)}</tr></thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}

/** The first cell holds the link, and the whole row can be clicked. */
export function Row({ href, name, selected, children }: { href: string; name: string; selected?: boolean; children: ComponentChildren }) {
  return <tr class={selected ? css.selected : undefined}><td><a href={href} aria-current={selected ? 'true' : undefined}>{name}</a></td>{children}</tr>
}

export function EmptyState({ icon = 'list', title, children, action }: {
  icon?: IconName; title: string; children: ComponentChildren; action?: ComponentChildren
}) {
  return <Panel><div class={css.empty}><Icon name={icon} size={28} /><h3>{title}</h3><p>{children}</p>{action}</div></Panel>
}

/** Without a percentage it shows stripes, and end should say how long it has taken. */
export function Progress({ label, percent, end, note }: { label: string; percent?: number; end?: string; note?: string }) {
  const known = percent !== undefined
  return (
    <div>
      <div class={css.progressHead}><span class={css.data}>{label}</span><b>{known ? `${percent}%` : end}</b></div>
      <div class={css.bar} role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}
        aria-valuetext={known ? undefined : 'Progress unknown'}>
        <div class={known ? css.fill : css.stripes} style={{ width: known ? `${percent}%` : '100%' }} />
      </div>
      {/* Announced at each tenth, because every change would be too much to listen to. */}
      <span class="visually-hidden" role="status">{known && `${Math.floor(percent / 10) * 10}% done`}</span>
      {note && <p class={css.note}>{note}</p>}
    </div>
  )
}

/** Steps before current are done. When current equals the number of steps, all are. */
export function Stepper({ label, steps, current, icon = 'play' }: { label: string; steps: string[]; current: number; icon?: IconName }) {
  return (
    <div>
      <ol class={css.stepper} aria-label={label}>
        {steps.map((step, i) => (
          <li key={step} class={i < current ? css.done : i === current ? css.now : undefined} aria-current={i === current ? 'step' : undefined}>
            {i <= current ? <Icon name={i < current ? 'check' : icon} /> : <span class={css.pending} />}
            {step}{i < current && <span class="visually-hidden">, done</span>}
          </li>
        ))}
      </ol>
      <p class={css.stepCount}>Step {Math.min(current + 1, steps.length)} of {steps.length}: {steps[Math.min(current, steps.length - 1)]}</p>
      <span class="visually-hidden" role="status">{current < steps.length ? `Now: ${steps[current]}` : 'All steps done'}</span>
    </div>
  )
}

/** Ruled rows of [name, value]. */
export function Details({ rows }: { rows: [string, ComponentChildren][] }) {
  return <dl class={css.details}>{rows.map(([name, value]) => <div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}</dl>
}

const checks = {
  passed: { icon: 'check', look: css.done, word: 'Passed' },
  checking: { icon: 'play', look: css.now, word: 'Checking…' },
  waiting: { icon: 'unknown', look: undefined, word: 'Waiting' },
  failed: { icon: 'cross', look: css.failed, word: 'Failed' },
} as const

export function Checklist({ label, items }: { label: string; items: { name: string; state: keyof typeof checks; detail?: string }[] }) {
  return (
    <ul class={css.checklist} aria-label={label} aria-live="polite">
      {items.map(({ name, state, detail }) => {
        const { icon, look, word } = checks[state]
        return <li key={name}><span class={look}><Icon name={icon} size={18} /></span><span>{name}</span><span>{detail ? `${word}: ${detail}` : word}</span></li>
      })}
    </ul>
  )
}

export type LogLine = { time: string; text: string; level?: 'warn' | 'error' }

export function Log({ label, lines }: { label: string; lines: LogLine[] }) {
  return (
    <div class={css.log} role="region" aria-label={label} tabIndex={0}>
      {lines.map(({ time, text, level }, i) => (
        <div key={i} class={level && css[level]}><span>{time}</span><span>{level && `${level.toUpperCase()} `}{text}</span></div>
      ))}
    </div>
  )
}

/** Shares of a total by storage class. size is the text for bytes. */
export function SplitBar({ parts }: { parts: { of: StorageClass; bytes: number; size: string }[] }) {
  return (
    <div>
      <div class={css.split} aria-hidden="true">{parts.map((p) => <span key={p.of} class={css[p.of]} style={{ flexGrow: p.bytes }} />)}</div>
      <dl class={css.splitRows}>{parts.map((p) => <div key={p.of}><dt><span class={`${css.swatch} ${css[p.of]}`} /><StorageClassName of={p.of} /></dt><dd>{p.size}</dd></div>)}</dl>
    </div>
  )
}

/** A number read from AWS. The last known value stays on screen whatever happens. */
export function RemoteValue({ label, value, state, date, problem, onRefresh }: {
  label: string
  value?: string
  state: Extract<Status, 'current' | 'stale' | 'refreshing' | 'unavailable'>
  /** When the value was read. */
  date?: string
  /** What went wrong and whether stored data is safe. Only when unavailable. */
  problem?: string
  onRefresh?: () => void
}) {
  const detail = date && { current: undefined, stale: `from ${date}`, refreshing: undefined, unavailable: `last known ${date}` }[state]
  return (
    <div class={css.remote}>
      <p class={css.overline}>{label}</p>
      <p class={css.value}>{value ?? 'Unknown'}</p>
      <p role="status"><StatusChip status={state} detail={detail} /></p>
      {problem && <p class={css.note}>{problem}</p>}
      {state !== 'current' && (
        <Button icon="refresh" busy={state === 'refreshing'} onClick={onRefresh}>
          {{ stale: 'Refresh from AWS', refreshing: 'Refreshing', unavailable: 'Try again' }[state]}
        </Button>
      )}
    </div>
  )
}
