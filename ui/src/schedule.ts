import { duration, when } from './format'
import type { Schedule } from './plan-data'

// Schedules follow the container's clock, which may differ from the browser's. The service sends its times
// with their offset, such as 2026-12-27T02:00:00+01:00, so the part before the offset is what that clock shows.
const clock = (time: string) => new Date(`${time.slice(0, 19)}Z`)

export const days = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

export const nightly: Schedule = { day: null, time: '02:00' }

export const scheduleName = ({ day, time }: Schedule) =>
  day === null ? `Nightly at ${time}` : `Weekly, ${days[day]} ${time}`

/** Fits after "Backs up a folder". */
export const everyTime = ({ day, time }: Schedule) => `every ${day === null ? 'night' : days[day]} at ${time}`

/** Stands alone, for a choice that may not be complete. */
export const chosenTime = ({ day, time }: Schedule) =>
  !time ? 'Not chosen yet' : day === null ? `Every night at ${time}` : `${days[day]}s at ${time}`

/** When a plan runs next, on the container's clock. */
export const whenThere = (time: string) => when(clock(time), 'UTC')

/** The same with the time left, such as ", in 3 h 12 min". now is the service's clock. */
export function nextRun(time: string, now?: string) {
  const left = now ? (Date.parse(time) - Date.parse(now)) / 1000 : 0
  return `${whenThere(time)}${left > 0 ? `, in ${duration(left)}` : ''}`
}

/** When a schedule that is not saved yet would run next. */
export function firstRun({ day, time }: Schedule, now: string) {
  const next = clock(`${now.slice(0, 10)}T${time}:00`)
  while (next <= clock(now) || (day !== null && next.getUTCDay() !== day)) next.setUTCDate(next.getUTCDate() + 1)
  return when(next, 'UTC')
}

export function zoneNote(now?: string) {
  const offset = now?.match(/[+-]\d\d:\d\d$/)?.[0] ?? ''
  return `Times use the container’s time zone${now ? `, UTC${offset}` : ''}.`
}
