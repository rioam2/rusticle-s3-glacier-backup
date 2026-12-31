import type { LiveRun } from './live'

export const when = (time: string | number | Date, timeZone?: string) =>
  new Date(time).toLocaleString([], {
    timeZone,
    weekday: 'short',
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
  })

/** In the units that AWS bills in: 1 GB is a billion bytes. */
export function size(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let n = 0
  for (; bytes >= 999.5 && n < units.length - 1; n++) bytes /= 1000
  return `${bytes < 10 && n ? Math.round(bytes * 10) / 10 : Math.round(bytes)} ${units[n]}`
}

export function duration(seconds: number) {
  if (seconds < 60) return `${Math.max(0, Math.round(seconds))} s`
  if (seconds >= 2 * 86_400) return `${(seconds / 86_400).toFixed(1)} days`
  const minutes = Math.round(seconds / 60)
  return minutes < 60 ? `${minutes} min` : `${Math.floor(minutes / 60)} h ${minutes % 60} min`
}

/** For a running backup, or undefined while that can't be told. */
export const timeLeft = ({ stalled, cancelled, progress }: LiveRun) =>
  progress.remaining === null || stalled || cancelled
    ? undefined
    : `About ${duration(Math.max(60, progress.remaining))} left`

export const hours = (n: number) => (n % 24 ? `${n} h` : n === 24 ? '1 day' : `${n / 24} days`)

export const count = (n: number, one: string) => `${n.toLocaleString()} ${one}${n === 1 ? '' : 's'}`

/** The service's reasons are written without a capital and a full stop. */
export const sentence = (reason: string) => `${reason[0].toUpperCase()}${reason.slice(1)}.`
