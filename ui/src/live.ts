import { useEffect, useState } from 'preact/hooks'
import type { AttentionItem } from './frame'
import { getSession, type Session } from './session'

export type LiveRun = {
  id: number
  name: string
  startedAt: number
  stalled: boolean
  /** The user cancelled it, and rustic has not stopped yet. */
  cancelled: boolean
  progress: {
    /** A place in runSteps. */
    step: number
    /** Bytes that were read, or didn't change. */
    done: number
    /** Bytes, or null until the scan has ended. */
    total: number | null
    /** Bytes. */
    uploaded: number
    /** Seconds, or null unless the estimate is reliable. */
    remaining: number | null
    /** In its log. */
    lines: number
  }
}
/** Rounded down, so that it only says 100% when all is read. Undefined while the total is unknown. */
export const percentOf = ({ progress: { done, total } }: LiveRun) =>
  total ? Math.min(100, Math.floor((done / total) * 100)) : undefined

/** What the service reports about itself on /api/events. */
export type ServiceState = {
  status: 'ok' | 'unhealthy'
  rustic: string
  error?: string
  /** plan is the one that it is about, or 0. */
  attention: (AttentionItem & { plan: number })[]
  /** The service's clock, with the offset of its time zone. */
  time: string
  running: LiveRun[]
  /** The plans that wait for their turn, first to last. */
  queued: number[]
  /** The number of the latest run that ended. */
  lastEnded: number
  /** The copy of the plans and settings on AWS. Missing if the service can't tell. savedAt is in Unix seconds. */
  settingsCopy?: { savedAt: number | null; status: 'saved' | 'behind' | 'failed' }
}

// The service sends an update every 5 seconds, so this much silence means the connection broke.
const silenceLimit = 12_000
const retryDelay = 2_000

/**
 * Follows the service while the page is visible. Call it once per page: a browser allows
 * only six connections to one site over plain HTTP.
 * onSessionEnd must stay the same function between renders, because a new one reconnects.
 * lostAt is when the last update came in, or null if none did.
 * Updates also stop when the session ends, which only the service can tell from a lost connection.
 */
export function useLive(onSessionEnd: (session: Session) => void) {
  const [state, setState] = useState<ServiceState>()
  const [lostAt, setLostAt] = useState<Date | null>()
  useEffect(() => {
    let source: EventSource | undefined
    let timer: ReturnType<typeof setTimeout> | undefined
    let last: Date | null = null
    let left = false
    const stop = () => {
      clearTimeout(timer)
      source?.close()
      source = undefined
    }
    const checkSession = (passive: boolean) => {
      getSession({ passive }).then(
        (session) => {
          // The banner needs a reason, also when another tab signed out and took the cookie along.
          if (!left && session.state !== 'signedIn') onSessionEnd({ ended: 'unknown', ...session })
        },
        () => {
          /* still lost */
        },
      )
    }
    // The browser's own retry gives up when a proxy answers with an error, so this one does it.
    const lost = () => {
      stop()
      setLostAt(last)
      timer = setTimeout(connect, retryDelay)
      checkSession(true)
    }
    const expectUpdate = () => {
      clearTimeout(timer)
      timer = setTimeout(lost, silenceLimit)
    }
    const connect = () => {
      let heard = false
      source = new EventSource('/api/events')
      source.onmessage = (e) => {
        heard = true
        last = new Date()
        setState(JSON.parse(e.data))
        setLostAt(undefined)
        expectUpdate()
      }
      source.onerror = () => {
        if (!heard) return lost()
        // The service ends the stream of a session that a new one replaced, as when the password changes.
        stop()
        connect()
      }
      expectUpdate()
    }
    const follow = () => {
      stop()
      if (!document.hidden) connect()
    }
    const onVisibility = () => {
      follow()
      if (!document.hidden) checkSession(false) // returning to the page is activity
    }
    follow()
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      left = true
      document.removeEventListener('visibilitychange', onVisibility)
      stop()
    }
  }, [onSessionEnd])
  return { state, lostAt }
}
