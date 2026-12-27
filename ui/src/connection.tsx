import { Checklist } from './data'
import { Banner } from './feedback'
import type { Test } from './queries'
import { NoAnswer } from './sign-in'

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
