import { useState } from 'preact/hooks'

/** "connect" and "kit" are the last steps of setup, after signing in. ended is set when the browser still has a session that is over. "unknown" is often a restart. */
export type Session = {
  state: 'setup' | 'connect' | 'kit' | 'signedOut' | 'signedIn'
  ended?: 'inactivity' | 'unknown'
}

/** Asking counts as activity and keeps the session alive, unless it is passive: nobody opened or returned to the page. */
export async function getSession({ passive = false } = {}): Promise<Session> {
  const res = await fetch(passive ? '/api/session?passive' : '/api/session', { signal: AbortSignal.timeout(10_000) })
  if (!res.ok) throw new Error(`session: ${res.status}`)
  return res.json()
}

export async function signOut() {
  const res = await fetch('/api/session', { method: 'DELETE', signal: AbortSignal.timeout(10_000) })
  if (!res.ok) throw new Error(`sign out: ${res.status}`)
}

type Result = 'right' | 'wrong' | 'signedOut' | 'paused' | 'conflict' | 'failed'
const results: Record<number, Result> = { 200: 'right', 204: 'right', 401: 'wrong', 409: 'conflict', 429: 'paused' }

/** Sends codes and passwords, which the service refuses for a while after too many wrong ones. onRight reads the answer. */
export function useAttempts() {
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const [pause, setPause] = useState<{ reopens: Date; minutes: number }>()
  const attempt = async (
    path: string,
    body: Record<string, string>,
    onRight?: (res: Response) => Promise<void>,
  ): Promise<Result> => {
    setBusy(true)
    let result: Result = 'failed'
    try {
      const res = await fetch(path, { method: 'POST', body: JSON.stringify(body) })
      result = results[res.status] ?? 'failed'
      if (result === 'right') await onRight?.(res)
      if (result === 'wrong' && (await res.json()).error === 'sign in first') result = 'signedOut'
      if (result === 'paused') {
        // The wait is counted here, because this computer's clock may differ from the server's.
        const wait = Number(res.headers.get('Retry-After')) * 1000
        setPause({ reopens: new Date((await res.json()).reopensAt), minutes: Math.ceil(wait / 60_000) })
        setTimeout(() => setPause(undefined), wait)
      }
    } catch {
      result = 'failed' // no answer, or half of one
    }
    setFailed(result === 'failed')
    setBusy(false)
    return result
  }
  return { busy, failed, pause, attempt }
}
