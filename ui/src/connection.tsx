import { useState } from 'preact/hooks'
import { Checklist, type CheckItem } from './data'
import { Banner } from './feedback'
import { NoAnswer } from './sign-in'

type Update = { checks: CheckItem[]; problem: { title: string; text: string } | null; passed: boolean }
type Test = Partial<Update> & {
  busy?: boolean
  /** No answer, or one that stopped halfway. */
  failed?: boolean
  refusal?: { field: 'settingsBlock' | 'keyId' | 'secretKey'; error: string }
}

/** Runs a connection test, which the service reports on check by check. */
export function useConnectionTest(onSessionEnd: () => void) {
  const [test, setTest] = useState<Test>({})
  const run = async (path: string, body?: Record<string, string>) => {
    let last: Test = {}
    setTest({ busy: true })
    try {
      const res = await fetch(path, { method: 'POST', body: JSON.stringify(body ?? {}) })
      if (res.status === 401) return onSessionEnd()
      if (res.status === 400) return setTest({ refusal: await res.json() })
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
          last = JSON.parse(message.slice('data: '.length))
          setTest({ ...last, busy: true })
        }
      }
    } catch {
      /* no answer */
    }
    setTest(last.passed || last.problem ? last : { failed: true })
  }
  return { test, run, clear: () => setTest({}) }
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
