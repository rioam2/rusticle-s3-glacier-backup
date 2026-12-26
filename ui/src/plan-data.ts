import { useQuery } from '@tanstack/preact-query'
import type { Status, StorageClass } from './status'

/** The names that AWS and the service use. */
export type ApiClass = 'GLACIER_IR' | 'GLACIER' | 'DEEP_ARCHIVE'
export type PlanSettings = { name: string; folders: string[]; exclusions: string[]; storageClass: ApiClass }
/** One backup. Times are in Unix seconds. */
export type Run = {
  id: number
  plan: number
  /** The plan's when the run started. */
  settings: PlanSettings
  startedAt: number
  /** Also null if Rusticle stopped during the run. */
  endedAt: number | null
  result: Extract<Status, 'running' | 'succeeded' | 'succeededWithWarnings' | 'failed' | 'interrupted'>
  problem: { title: string; text: string } | null
  snapshot: string
  files: number
  changed: number
  added: number
  unread: number
  output: string
  unreadFiles?: { path: string; reason: string }[]
}
/** runs holds the latest ones, newest first. */
export type Plan = PlanSettings & { id: number; lastSnapshotAt: number | null; runs: Run[] }
/** plan is the one that the folder belongs to, or 0. reason is why it can't be chosen. */
export type Sources = { folders: { path: string; plan: number; reason: string }[]; classes: ApiClass[] }

export const classOf: Record<ApiClass, StorageClass> = {
  GLACIER_IR: 'instant',
  GLACIER: 'flexible',
  DEEP_ARCHIVE: 'deep',
}

// Prices are from docs/research/rustic-behavior.md, for a GB, rounded to the cent for a TB.
export const classFacts: Record<StorageClass, [string, string][]> = {
  instant: [
    ['Storage', 'About $4.00 per TB per month'],
    ['Restore wait', 'None. Restores start at once'],
    ['Minimum charge', '90 days'],
    ['Suits', 'Appdata you may need today'],
  ],
  flexible: [
    ['Storage', 'About $3.60 per TB per month'],
    ['Restore wait', 'Hours, typically 3 to 12'],
    ['Minimum charge', '90 days'],
    ['Suits', 'Documents, rarely read'],
  ],
  deep: [
    ['Storage', 'About $0.99 per TB per month'],
    ['Restore wait', 'Up to about 2 days'],
    ['Minimum charge', '180 days'],
    ['Suits', 'Photos and old archives'],
  ],
}

export async function read<T>(path: string): Promise<T | null> {
  const res = await fetch(path, { signal: AbortSignal.timeout(10_000) })
  if (res.status === 404) return null
  if (!res.ok) throw new Error(`${path}: ${res.status}`)
  return res.json()
}

export const plansKey = ['runs', 'plans']
export const usePlans = () =>
  useQuery({ queryKey: plansKey, queryFn: () => read<{ plans: Plan[] }>('/api/plans').then((a) => a!.plans) })

export const sourcesKey = ['sources']
export const useSources = () =>
  useQuery({ queryKey: sourcesKey, queryFn: () => read<Sources>('/api/sources').then((a) => a!) })

/** Starts a run and opens its page. The answer is why the service refused, if it did. */
export async function startRun(plan: number, onSessionEnd: () => void): Promise<string | undefined> {
  const res = await fetch(`/api/plans/${plan}/runs`, { method: 'POST', signal: AbortSignal.timeout(10_000) })
  if (res.status === 401) return onSessionEnd() as undefined
  if (res.status === 500) throw new Error(`start the plan: ${res.status}`)
  const answer = await res.json()
  if (!res.ok) return answer.error
  location.href = `/runs/${answer.id}`
}

/** A run that has not ended. The service allows one. */
export const runningRun = (plans: Plan[]) => plans.map((p) => p.runs[0]).find((r) => r?.result === 'running')
