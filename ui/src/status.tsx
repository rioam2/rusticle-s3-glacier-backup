import type { ComponentChildren } from 'preact'
import { Icon, type IconName } from './icons'
import css from './status.module.css'

export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'muted'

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
  interrupted: { icon: 'bolt', tone: 'warn', word: 'Interrupted' },
  // Plans
  healthy: { icon: 'check', tone: 'ok', word: 'Healthy' },
  onTimeWithWarnings: { icon: 'warning', tone: 'warn', word: 'On time, with warnings' },
  late: { icon: 'clock', tone: 'danger', word: 'Late' },
  waiting: { icon: 'hourglass', tone: 'muted', word: 'Waiting' },
  disabled: { icon: 'minus', tone: 'muted', word: 'Disabled' },
  noBackupYet: { icon: 'unknown', tone: 'muted', word: 'No backup yet' },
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
  return <span class={`${css.chip} ${css.status} ${css[tone]}`}><Icon name={icon} size={15} />{text}</span>
}

export function MetaChip({ children }: { children: ComponentChildren }) {
  return <span class={`${css.chip} ${css.meta}`}>{children}</span>
}

export function CountBadge({ children }: { children: ComponentChildren }) {
  return <span class={css.count}>{children}</span>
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
  return <span class={css.storageClass}><Icon name={icon} size={size} /><span>{name}</span></span>
}
