import { render } from 'preact'
import './base.css'
import { Banner } from './feedback'
import { Frame } from './frame'
import { useLive } from './live'

function App() {
  const { state, lostAt } = useLive()
  const problem = state?.status === 'unhealthy'
    ? { title: 'Rusticle is unhealthy', text: `${state.error}. No backups exist yet, so none are affected. Check the container log.` }
    : undefined
  return (
    <Frame sections={[{ name: 'Overview', href: '/' }]} current="Overview" attention={problem ? [problem] : []} running={[]} lostAt={lostAt}>
      <div class="flex flex-col gap-4">
        <h1>Overview</h1>
        <p>There is nothing to set up yet. This page only shows that the service runs.</p>
        {problem
          ? <Banner tone="danger" title={problem.title} takeFocus>{problem.text}</Banner>
          : state
            ? <Banner tone="ok" title="The service is running">Using rustic {state.rustic}.</Banner>
            : <p role="status">Checking the service…</p>}
      </div>
    </Frame>
  )
}

render(<App />, document.getElementById('app')!)
