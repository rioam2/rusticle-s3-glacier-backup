import { useMutation, useQueryClient } from '@tanstack/preact-query'
import { useState } from 'preact/hooks'
import { Checklist, type CheckItem } from './data'
import { Banner } from './feedback'
import { NoAnswer } from './sign-in'

/** The stored connection, as GET /api/connection answers it. */
export const connectionKey = ['connection']

type Update = { checks: CheckItem[]; problem: { title: string; text: string } | null; passed: boolean }
/** error is set if setup was finished in another tab during the test. */
type Message = Update | { error: string }
type Test = Partial<Update> & {
  busy?: boolean
  /** No answer, or one that stopped halfway. */
  failed?: boolean
  refusal?: { field: 'settingsBlock' | 'keyId' | 'secretKey'; error: string }
}

/** Runs a connection test, which the service reports on check by check. */
export function useConnectionTest(path: string, onSessionEnd: () => void) {
  const queryClient = useQueryClient()
  const [progress, setProgress] = useState<Test>({})
  const { data, isPending, isError, mutate, reset } = useMutation({
    mutationFn: async (body: Record<string, string>): Promise<Test> => {
      let last: Test = {}
      setProgress(last)
      const res = await fetch(path, { method: 'POST', body: JSON.stringify(body) })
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

/** The checks so far, and what to do if one failed. */
export function ConnectionTest({ test, passed }: { test: Test; passed: string }) {
  return (
    <>
      {test.checks && (
        <div>
          <h2 class="type-overline mb-2 text-muted">Connection test</h2>
          <Checklist label="Connection checks" items={test.checks} />
        </div>
      )}
      {test.failed && <NoAnswer />}
      {!test.busy && test.problem && (
        <Banner tone="danger" title={test.problem.title} takeFocus>
          {test.problem.text}
        </Banner>
      )}
      {!test.busy && test.passed && (
        <Banner tone="ok" title="Connection works" takeFocus>
          {passed} This test never writes to AWS, so a missing write permission may only show at the first backup.
        </Banner>
      )}
    </>
  )
}
