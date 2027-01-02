import type { Status, StorageClass } from './status'

/** The names that AWS and the service use. */
export type ApiClass = 'GLACIER_IR' | 'GLACIER' | 'DEEP_ARCHIVE'
/** What a run keeps a copy of. */
export type RunSettings = { name: string; folders: string[]; exclusions: string[]; storageClass: ApiClass }
/** In the container's time zone. day 0 is Sunday, and null is every day. */
export type Schedule = { day: number | null; time: string }
/** Everything the user chooses for a plan. */
export type PlanSettings = RunSettings & {
  schedule: Schedule
  enabled: boolean
  /** The names of those that stop during its backups. */
  containers: string[]
  /** Whether it starts late if another backup runs at its time. Without containers, it always does. */
  runLate: boolean
  /** How long the containers may stay stopped. */
  stopHours: number
}
/** As in the service. */
export const maxStopHours = 168
/** One backup. Times are in Unix seconds. */
export type Run = {
  id: number
  plan: number
  /** The plan's when the run started. */
  settings: RunSettings
  /** When its plan joined the queue. Null for runs from before the queue. */
  queuedAt: number | null
  /** The one backup that it waited for. Empty if it didn't wait, or for several. */
  queuedBehind: string
  startedAt: number
  /** Also null if Rusticle stopped during the run. */
  endedAt: number | null
  result: Extract<Status, 'running' | 'succeeded' | 'succeededWithWarnings' | 'failed' | 'cancelled' | 'interrupted'>
  problem: { title: string; text: string } | null
  snapshot: string
  files: number
  changed: number
  added: number
  unread: number
  output: string
  /** When the user cancelled it, or null. It stays running until rustic has stopped. A cancelled run without it was skipped. */
  cancelledAt: number | null
  /** The place in runSteps where it failed or was cancelled, or null if unknown. */
  step: number | null
  /** Whether it failed because a folder is empty that had files. */
  foundEmpty: boolean
  /** Whether much less is in its snapshot than in the last one that passed. */
  dropped: boolean
  /** When the user confirmed that, or null. */
  dropConfirmedAt: number | null
  /** How many failed runs right before it this one makes up for. */
  retry: number
  /** When it is tried again, or null. */
  retryAt: number | null
  /** When it last made progress, or null unless it is stalled. */
  stalledSince: number | null
  unreadFiles?: { path: string; reason: string }[]
  /** What it stopped, in that order. problem says why one did not start again. */
  containers?: { name: string; stoppedAt: number; startedAt: number | null; problem: string }[]
}
export type Plan = PlanSettings & {
  id: number
  /** The last good one. A large drop in files counts once it is confirmed. */
  lastSnapshotAt: number | null
  /** The same, but a large drop in files always counts. This decides whether the plan is late. */
  lastBackupAt: number | null
  /** The run whose large drop in files nobody confirmed yet, or null. It has the newest snapshot. */
  drop: number | null
  /** With the offset of the container's time zone, or null if the plan is disabled. */
  nextRunAt: string | null
  /** Since when it waits for its turn, or null. */
  queuedAt: number | null
  /** When it gives up waiting, or null unless it does. */
  skipsAt: number | null
  /** The latest ones, newest first. */
  runs: Run[]
  /** Whether it is protected. Waiting means that its schedule is newer than its last backup. */
  health: Extract<
    Status,
    | 'healthy'
    | 'onTimeWithWarnings'
    | 'late'
    | 'failed'
    | 'interrupted'
    | 'stalled'
    | 'waiting'
    | 'noBackupYet'
    | 'disabled'
  >
}
/** plan is the one that the folder belongs to, or 0. reason is why it can't be chosen. */
export type Sources = { folders: { path: string; plan: number; reason: string }[]; classes: ApiClass[] }

/** One that a plan can stop. */
export type Container = {
  name: string
  running: boolean
  /** Those that have to run before it does, so that it stops first. */
  needs: string[]
  /** The one whose network it shares, or empty. */
  networkOf: string
  /** Whether Rusticle reaches Docker through it. */
  proxy: boolean
}

/** What the service said about a plan that was saved. */
export type PlanAnswer = {
  errors?: Partial<Record<keyof PlanSettings, string>>
  missing?: string
  error?: string
  /** reason is empty if the service did not say. */
  notStarted?: { plan: number; reason: string }
}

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

export const runSteps = ['Starting', 'Scanning files', 'Uploading', 'Writing snapshot', 'Finished']

/** Whether it was cancelled or skipped while it waited for its turn. The service then records no other times. */
export const neverStarted = (run: Run) =>
  run.result === 'cancelled' && run.step === null && run.endedAt === run.startedAt

export const runStatus = (run: Run): Status =>
  run.stalledSince ? 'stalled' : run.result === 'cancelled' && !run.cancelledAt ? 'skipped' : run.result

/** How often the service tries a failed backup again: the number of its retryDelays. */
export const maxRetries = 3

/** What a plan does now, or else how its last run ended. */
export const planStatus = (plan: Plan): Status =>
  plan.runs[0]?.result === 'running'
    ? runStatus(plan.runs[0])
    : plan.queuedAt
      ? 'queued'
      : !plan.enabled
        ? 'disabled'
        : plan.runs[0]
          ? runStatus(plan.runs[0])
          : 'noBackupYet'

/** Whether a plan still has everything to upload, and has not begun. */
export const beforeFirstUpload = (plan: Plan) =>
  !plan.lastSnapshotAt && !['running', 'stalled', 'queued'].includes(planStatus(plan))

/** A run that has not ended. The service allows one. */
export const runningRun = (plans: Plan[]) => plans.map((p) => p.runs[0]).find((r) => r?.result === 'running')
