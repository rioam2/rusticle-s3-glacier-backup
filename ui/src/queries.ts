import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/preact-query'
import { useEffect, useRef, useState } from 'preact/hooks'
import type { CheckItem } from './data'
import { sentence } from './format'
import type { Container, Plan, PlanAnswer, PlanSettings, Run, Sources } from './plan-data'

async function read<T>(path: string): Promise<T | null> {
  const res = await fetch(path, { signal: AbortSignal.timeout(10_000) })
  if (res.status === 404) return null
  if (!res.ok) throw new Error(`${path}: ${res.status}`)
  return res.json()
}

/** Everything that changes when a run starts or ends, or when a plan joins or leaves the queue. */
export const runsKey = ['runs']
const plansKey = [...runsKey, 'plans']
export const usePlans = () =>
  useQuery({ queryKey: plansKey, queryFn: () => read<{ plans: Plan[] }>('/api/plans').then((a) => a!.plans) })

const sourcesKey = ['sources']
export const useSources = () =>
  useQuery({ queryKey: sourcesKey, queryFn: () => read<Sources>('/api/sources').then((a) => a!) })

/** The bytes in some folders. The service reads all of them for it, so it is asked once for each choice while the page is open. */
export const useSourceSize = (folders: string[]) =>
  useQuery({
    queryKey: ['size', ...folders],
    queryFn: async ({ signal }): Promise<number> => {
      const query = new URLSearchParams(folders.map((f) => ['folder', f]))
      const res = await fetch(`/api/sources/size?${query}`, { signal })
      if (!res.ok) throw new Error(`folder size: ${res.status}`)
      return (await res.json()).bytes
    },
    enabled: folders.length > 0,
    staleTime: Infinity,
    gcTime: Infinity,
  })

/** Starts a run and opens its page, or the plan's if it has to wait. The answer is why the service refused, if it did. */
async function startRun(plan: number, onSessionEnd: () => void, allowEmpty = false): Promise<string | undefined> {
  const res = await fetch(`/api/plans/${plan}/runs${allowEmpty ? '?allowEmpty=true' : ''}`, {
    method: 'POST',
    signal: AbortSignal.timeout(10_000),
  })
  if (res.status === 401) return onSessionEnd() as undefined
  if (res.status === 500) throw new Error(`start the plan: ${res.status}`)
  const answer = await res.json()
  if (!res.ok) return answer.error
  location.href = answer.id ? `/runs/${answer.id}` : `/plans/${plan}`
}

export const useRun = (id: number) =>
  useQuery({ queryKey: [...runsKey, id], queryFn: () => read<Run>(`/api/runs/${id}`) })

/** Pages of runs, newest first. plan is a number as text. Empty filters match every run. */
export const useHistory = (plan: string, result: string) =>
  useInfiniteQuery({
    queryKey: [...runsKey, 'history', plan, result],
    queryFn: ({ pageParam }) =>
      read<{ runs: Run[]; total: number }>(
        `/api/runs?${new URLSearchParams({ plan, result, before: String(pageParam) })}`,
      ).then((a) => a!),
    initialPageParam: 0, // from the newest
    getNextPageParam: (last, pages) =>
      pages.reduce((n, p) => n + p.runs.length, 0) < last.total ? last.runs.at(-1)?.id : undefined,
    placeholderData: keepPreviousData,
  })

/** The end of a run's log, read again when lines changes and when the run ends. Null if there is none. */
export const useRunLog = (run: number, lines?: number) =>
  useQuery({
    queryKey: ['log', run, lines ?? 'ended'],
    queryFn: () =>
      read<{ lines: { time: number | null; level: '' | 'WARN' | 'ERROR'; text: string }[]; more: boolean }>(
        `/api/runs/${run}/log`,
      ),
    placeholderData: keepPreviousData,
  })

/** Cancels a run or one that waits, or confirms its drop in files. The answer is why the service refused, if it did. */
export function useChangeRun(path: string, method: 'POST' | 'DELETE', onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (): Promise<string | undefined> => {
      const res = await fetch(path, { method, signal: AbortSignal.timeout(10_000) })
      if (res.status === 401) return onSessionEnd() as undefined
      if (res.status === 500) throw new Error(`${path}: ${res.status}`)
      if (!res.ok) return (await res.json()).error
    },
    // Returned, so that the button stays busy until the page shows what became of the run.
    onSettled: () => queryClient.invalidateQueries({ queryKey: runsKey }),
  })
}

const uploadLimitKey = ['upload-limit']
/** In Mbit/s, or null if uploads are not limited. */
export const useUploadLimit = () =>
  useQuery({
    queryKey: uploadLimitKey,
    queryFn: () => read<{ mbit: number | null }>('/api/upload-limit').then((a) => a!.mbit),
  })

/** The answer is why the service refused, if it did. */
export function useSaveUploadLimit(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (mbit: number | null): Promise<string | undefined> => {
      const res = await fetch('/api/upload-limit', {
        method: 'PUT',
        body: JSON.stringify({ mbit }),
        signal: AbortSignal.timeout(10_000),
      })
      if (res.status === 401) return onSessionEnd() as undefined
      if (res.status === 400) return sentence((await res.json()).error)
      if (!res.ok) throw new Error(`save the upload limit: ${res.status}`)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: uploadLimitKey }),
  })
}

const dockerKey = ['docker']
/** Where Rusticle reaches Docker, or null if it has no access. */
export const useDocker = () =>
  useQuery({
    queryKey: dockerKey,
    queryFn: () => read<{ endpoint: string | null }>('/api/docker').then((a) => a!.endpoint),
  })

/** Saves the endpoint, or removes it with null. The answer is why the service refused, if it did. */
export function useSaveDocker(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (endpoint: string | null): Promise<string | undefined> => {
      const res = await fetch('/api/docker', {
        method: 'PUT',
        body: JSON.stringify({ endpoint }),
        signal: AbortSignal.timeout(10_000),
      })
      if (res.status === 401) return onSessionEnd() as undefined
      if (res.status === 400) return sentence((await res.json()).error)
      if (!res.ok) throw new Error(`save the Docker endpoint: ${res.status}`)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: dockerKey }),
  })
}

/** Tries an endpoint without saving it. problem is empty if it can be used. */
export const useTestDocker = (onSessionEnd: () => void) =>
  useMutation({
    mutationFn: async (endpoint: string): Promise<{ containers: number; problem: string; unrestricted: boolean }> => {
      // The service makes up to four calls and gives Docker 10 seconds for each.
      const res = await fetch('/api/docker/test', {
        method: 'POST',
        body: JSON.stringify({ endpoint }),
        signal: AbortSignal.timeout(45_000),
      })
      if (res.status === 401) onSessionEnd()
      if (res.status === 400) return { containers: 0, problem: (await res.json()).error, unrestricted: false }
      if (!res.ok) throw new Error(`test the Docker endpoint: ${res.status}`)
      return res.json()
    },
  })

/** What plans can stop. The service asks Docker each time. on is false without access, and problem says why there is no list. */
export const useContainers = () =>
  useQuery({
    queryKey: [...dockerKey, 'containers'],
    queryFn: async (): Promise<{ on: boolean; containers: Container[]; problem: string }> => {
      const res = await fetch('/api/containers', { signal: AbortSignal.timeout(25_000) })
      if (!res.ok) throw new Error(`containers: ${res.status}`)
      return res.json()
    },
  })

export function useStartRun(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ plan, allowEmpty }: { plan: number; allowEmpty?: boolean }) =>
      startRun(plan, onSessionEnd, allowEmpty),
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: runsKey })
    },
  })
}

/** Enables or disables a plan. The answer is why the service refused, if it did. */
export function useSetEnabled(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ plan, enabled }: { plan: number; enabled: boolean }): Promise<string | undefined> => {
      const res = await fetch(`/api/plans/${plan}`, {
        method: 'PUT',
        body: JSON.stringify({ enabled }),
        signal: AbortSignal.timeout(10_000),
      })
      if (res.status === 401) return onSessionEnd() as undefined
      if (res.status === 500) throw new Error(`enable the plan: ${res.status}`)
      if (res.ok) return
      const { error, errors = {}, missing }: PlanAnswer = await res.json()
      return error ? sentence(error) : missing ? `${missing} is missing.` : Object.values(errors).join(' ')
    },
    // Returned, so that the switch shows the choice until the plan is read again.
    onSettled: () => queryClient.invalidateQueries({ queryKey: plansKey }),
  })
}

/** Creates a plan, or saves the one with this id. Its variable says whether to run it afterwards. */
export function useSavePlan(settings: Partial<PlanSettings>, onSessionEnd: () => void, id?: number) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (run: boolean): Promise<PlanAnswer> => {
      const res = await fetch(id ? `/api/plans/${id}` : '/api/plans', {
        method: id ? 'PUT' : 'POST',
        body: JSON.stringify(settings),
        signal: AbortSignal.timeout(15_000),
      })
      if (res.status === 401) {
        onSessionEnd()
        return {}
      }
      if (res.status === 500) throw new Error(`save the plan: ${res.status}`)
      if (!res.ok) return res.json()
      const saved = id ?? (await res.json()).id
      if (run) {
        // The plan exists from here on, so whatever happens, it must not be created again.
        const reason = await startRun(saved, onSessionEnd).catch(() => '')
        return reason !== undefined ? { notStarted: { plan: saved, reason } } : {}
      }
      location.href = `/plans/${saved}`
      return {}
    },
    onSettled: () => {
      // Another tab may have used a folder or the name. The form keeps what was typed.
      queryClient.invalidateQueries({ queryKey: plansKey })
      queryClient.invalidateQueries({ queryKey: sourcesKey })
    },
  })
}

type Limit = { values: number[] | null; readAt: string | null; failed: boolean }
/** The stored connection. */
export type Connection = {
  settingsBlock: string
  keyId: string
  testedAt: string
  problem: { title: string; text: string } | null
  /** missedBackupAlarm is [on, firing] with 1 for yes, and alertAddresses is [confirmed, not confirmed yet]. */
  limits: Record<'lockDays' | 'recoveryDays' | 'missedBackupHours' | 'massDeletion', Limit> &
    Partial<Record<'missedBackupAlarm' | 'alertAddresses', Limit>>
}

const connectionKey = ['connection']
async function getConnection(): Promise<Connection> {
  const res = await fetch('/api/connection', { signal: AbortSignal.timeout(10_000) })
  if (!res.ok) throw new Error(`connection: ${res.status}`)
  return res.json()
}

// The service also reads the values from AWS while a page is open.
export const useConnection = () =>
  useQuery({ queryKey: connectionKey, queryFn: getConnection, refetchInterval: 5 * 60_000 })

/** Has the service read the values from AWS now. Those that can't be read are marked as failed. */
export function useRefreshAWS(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      // The service gives AWS 30 seconds.
      const res = await fetch('/api/connection/refresh', { method: 'POST', signal: AbortSignal.timeout(40_000) })
      if (res.status === 401) onSessionEnd()
      else if (!res.ok) throw new Error(`refresh: ${res.status}`)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: connectionKey }),
  })
}

type Update = { checks: CheckItem[]; problem: { title: string; text: string } | null; passed: boolean }
/** error is set if setup was finished in another tab during the test. */
type Message = Update | { error: string }
export type Test = Partial<Update> & {
  busy?: boolean
  /** No answer, or one that stopped halfway. */
  failed?: boolean
  refusal?: { field: 'settingsBlock' | 'keyId' | 'secretKey'; error: string }
}

/** Runs a connection test, which the service reports on check by check. It stops, and saves nothing, when its component goes away. */
export function useConnectionTest(path: string, onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  const [progress, setProgress] = useState<Test>({})
  const requestRef = useRef<AbortController>(null)
  useEffect(() => () => requestRef.current?.abort(), [])
  const { data, isPending, isError, mutate, reset } = useMutation({
    mutationFn: async (body: Record<string, string>): Promise<Test> => {
      let last: Test = {}
      setProgress(last)
      const { signal } = (requestRef.current = new AbortController())
      const res = await fetch(path, { method: 'POST', body: JSON.stringify(body), signal })
      if (res.status === 401 || res.status === 409) {
        onSessionEnd() // or setup was finished in another tab
        return {}
      }
      if (res.status === 400) return { refusal: await res.json() }
      if (!res.ok || !res.body) throw new Error(`connection test: ${res.status}`)
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
      let text = ''
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        text += value
        const messages = text.split('\n\n')
        text = messages.pop()!
        for (const message of messages) {
          const update: Message = JSON.parse(message.slice('data: '.length))
          if ('error' in update) {
            onSessionEnd()
            return {}
          }
          last = update
          setProgress(last)
        }
      }
      if (!last.passed && !last.problem) throw new Error('connection test: stopped halfway')
      return last
    },
    // Not returned, so that the result doesn't wait for it.
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: connectionKey })
    },
  })
  const test: Test = isPending ? { ...progress, busy: true } : isError ? { failed: true } : (data ?? {})
  return { test, run: mutate, clear: reset }
}

/** What a channel answered to the latest alerts. Failures count from the last one it accepted. */
export type AlertChannel = {
  acceptedAt: number | null
  failures: number
  lastFailure: { run: number; plan: string; result: Run['result']; at: number; problem: string } | null
}
/** webhook is null without one. Its address is never sent here. */
type Alerts = { install: string; email: AlertChannel; webhook: AlertChannel | null }

export const alertsKey = ['alerts']
export const useAlerts = () =>
  useQuery({ queryKey: alertsKey, queryFn: () => read<Alerts>('/api/alerts').then((a) => a!) })

/** Saves the webhook's address, or removes it with null. The answer is why the service refused, if it did. */
export function useSaveWebhook(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (address: string | null): Promise<string | undefined> => {
      const res = await fetch('/api/alerts/webhook', {
        ...(address === null ? { method: 'DELETE' } : { method: 'PUT', body: JSON.stringify({ address }) }),
        signal: AbortSignal.timeout(10_000),
      })
      if (res.status === 401) return onSessionEnd() as undefined
      if (res.status === 400) return sentence((await res.json()).error)
      if (!res.ok) throw new Error(`save the webhook: ${res.status}`)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: alertsKey }),
  })
}

/** Sends a test alert. The answer says why each channel did not accept it and what to do, with an empty text for one that did. */
export function useTestAlert(onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (): Promise<{ email?: string; webhook?: string }> => {
      // The service gives AWS 30 seconds.
      const res = await fetch('/api/alerts/test', { method: 'POST', signal: AbortSignal.timeout(40_000) })
      if (res.status === 401) {
        onSessionEnd()
        return {}
      }
      if (!res.ok) throw new Error(`test alert: ${res.status}`)
      return res.json()
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: alertsKey }),
  })
}

/** onStale asks the service again how far setup is. */
export const useRepositoryPassword = (onStale: () => void) =>
  useQuery({
    queryKey: ['repository-password'],
    queryFn: async (): Promise<string> => {
      const res = await fetch('/api/repository-password', { method: 'POST', signal: AbortSignal.timeout(10_000) })
      if (res.status === 401 || res.status === 409) {
        onStale() // the session is over, or setup was finished in another tab
        return ''
      }
      if (!res.ok) throw new Error(`repository password: ${res.status}`)
      return (await res.json()).password
    },
    refetchOnWindowFocus: false,
  })
