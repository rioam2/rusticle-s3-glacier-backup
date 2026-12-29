import { useEffect, useState } from 'preact/hooks'
import type { AttentionItem } from './frame'
import { getSession, type Session } from './session'

/** What the service reports about itself on /api/events. */
export type ServiceState = {
  status: 'ok' | 'unhealthy'
  rustic: string
  error?: string
  attention: AttentionItem[]
  /** The service's clock, with the offset of its time zone. */
  time: string
  running: { id: number; name: string; startedAt: number; stalled: boolean }[]
  /** The plans that wait for their turn, first to last. */
  queued: number[]
  /** The number of the latest run that ended. */
  lastEnded: number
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
      source = new EventSource('/api/events')
      source.onmessage = (e) => {
        last = new Date()
        setState(JSON.parse(e.data))
        setLostAt(undefined)
        expectUpdate()
      }
      source.onerror = lost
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
