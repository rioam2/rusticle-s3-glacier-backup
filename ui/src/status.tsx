import type { ComponentChildren } from 'preact'
import { Icon, type IconName } from './icons'

export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'muted'

/** Sets the color that text-tone, bg-tone and border-tone use inside an element. */
export const tones: Record<Tone, string> = {
  ok: '[--tone:var(--color-status-ok)]',
  info: '[--tone:var(--color-status-info)]',
  warn: '[--tone:var(--color-status-warn)]',
  danger: '[--tone:var(--color-status-danger)]',
  muted: '[--tone:var(--color-text-muted)]',
}

const chip = 'inline-flex items-center gap-1.5 rounded-control border py-[3px] pr-2.5 type-label'

type Look = { icon: IconName; tone: Tone; word: string }

// Every status has its own word. Only success and current data are green.
const statuses = {
  // Runs
  queued: { icon: 'hourglass', tone: 'muted', word: 'Queued' },
  running: { icon: 'play', tone: 'info', word: 'Running' },
  thawing: { icon: 'droplet', tone: 'info', word: 'Thawing' },
  stalled: { icon: 'pause', tone: 'warn', word: 'Stalled' },
  succeeded: { icon: 'check', tone: 'ok', word: 'Succeeded' },
  succeededWithWarnings: { icon: 'warning', tone: 'warn', word: 'Succeeded with warnings' },
  failed: { icon: 'cross', tone: 'danger', word: 'Failed' },
  cancelled: { icon: 'slash', tone: 'muted', word: 'Cancelled' },
  skipped: { icon: 'minus', tone: 'warn', word: 'Skipped' },
  interrupted: { icon: 'bolt', tone: 'warn', word: 'Interrupted' },
  // Plans
  healthy: { icon: 'check', tone: 'ok', word: 'Healthy' },
  onTimeWithWarnings: { icon: 'warning', tone: 'warn', word: 'On time, with warnings' },
  late: { icon: 'clock', tone: 'danger', word: 'Late' },
  waiting: { icon: 'hourglass', tone: 'muted', word: 'Waiting' },
  disabled: { icon: 'minus', tone: 'muted', word: 'Disabled' },
  noBackupYet: { icon: 'unknown', tone: 'muted', word: 'No backup yet' },
  // Channels for alerts. One that accepts an alert may still not deliver it.
  accepted: { icon: 'check', tone: 'info', word: 'Last alert accepted' },
  notAccepted: { icon: 'cross', tone: 'danger', word: 'Last alert not accepted' },
  noAlertYet: { icon: 'unknown', tone: 'muted', word: 'Not tried yet' },
  // The settings copy
  copySaved: { icon: 'check', tone: 'info', word: 'Up to date' },
  copyBehind: { icon: 'clock', tone: 'warn', word: 'Behind' },
  copyFailed: { icon: 'cross', tone: 'danger', word: 'Not saved' },
  // Data
  current: { icon: 'check', tone: 'ok', word: 'Data current' },
  stale: { icon: 'clock', tone: 'warn', word: 'Stale' },
  refreshing: { icon: 'refresh', tone: 'info', word: 'Refreshing…' },
  unavailable: { icon: 'unknown', tone: 'muted', word: 'Unavailable' },
} satisfies Record<string, Look>

export type Status = keyof typeof statuses

/** detail follows the word: "Running · 42%". A waiting status names what it waits for instead. */
export function StatusChip({ status, detail }: { status: Status; detail?: string }) {
  const { icon, tone, word } = statuses[status]
  const text = !detail ? word : status === 'waiting' ? `Waiting for ${detail}` : `${word} · ${detail}`
  return (
    <span class={`${chip} border-tone/55 bg-tone/14 pl-2 text-tone ${tones[tone]}`}>
      <Icon name={icon} size={15} />
      {text}
    </span>
  )
}

export function MetaChip({ children }: { children: ComponentChildren }) {
  return <span class={`${chip} border-field pl-2.5 font-normal`}>{children}</span>
}

export function CountBadge({ children }: { children: ComponentChildren }) {
  return (
    <span class="type-caption inline-grid h-5 min-w-5 place-items-center rounded-control bg-info/14 px-1.5 font-semibold text-info">
      {children}
    </span>
  )
}

// Fastest to slowest to retrieve.
export const storageClasses = {
  instant: { icon: 'rocket', name: 'Instant Retrieval' },
  flexible: { icon: 'sneaker', name: 'Flexible Retrieval' },
  deep: { icon: 'snowflake', name: 'Deep Archive' },
} satisfies Record<string, { icon: IconName; name: string }>

export type StorageClass = keyof typeof storageClasses

/** A storage class icon never appears without the name. */
export function StorageClassName({ of, size = 18 }: { of: StorageClass; size?: number }) {
  const { icon, name } = storageClasses[of]
  return (
    <span class="inline-flex items-center gap-2">
      <Icon name={icon} size={size} class="text-action" />
      <span>{name}</span>
    </span>
  )
}
