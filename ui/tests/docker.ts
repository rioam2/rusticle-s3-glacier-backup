import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'

type Container = {
  name: string
  state?: 'running' | 'exited'
  network?: string
  ip?: string
  service?: string
  needs?: string
}

/** Answers like Docker behind a socket proxy. The Go tests cover the order, and one of them uses the real Docker. */
export class StandInDocker {
  containers: Container[] = []
  /** Lets Rusticle create containers, as the raw socket does. */
  raw = false
  /** Containers that don't start. */
  broken: string[] = []
  /** Refuses everything. */
  refuses = false
  private server?: Server

  /** Returns the endpoint. */
  async start(...containers: Container[]) {
    this.containers = containers.map((c) => ({ ...c })) // tests share them
    const server = (this.server = createServer((req, res) => {
      const answer = (status: number, body?: unknown) => res.writeHead(status).end(body && JSON.stringify(body))
      const [, , id, verb] = req.url!.split('/')
      if (this.refuses) return answer(403)
      if (req.url === '/containers/json?all=true')
        return answer(
          200,
          this.containers.map((c) => ({
            Id: c.name,
            Names: [`/${c.name}`],
            State: c.state ?? 'running',
            HostConfig: { NetworkMode: c.network ? `container:${c.network}` : 'home' },
            NetworkSettings: { Networks: { home: { IPAddress: c.ip ?? '' } } },
            Labels: {
              'com.docker.compose.project': 'nas',
              'com.docker.compose.service': c.service ?? c.name,
              ...(c.needs && { 'com.docker.compose.depends_on': `${c.needs}:service_started:false` }),
            },
          })),
        )
      if (id === 'create') return answer(this.raw ? 400 : 403)
      const container = this.containers.find((c) => c.name === id)
      if (!container) return answer(404)
      if (verb === 'start' && this.broken.includes(id)) return answer(500, { message: 'port is already allocated' })
      container.state = verb === 'start' ? 'running' : 'exited'
      answer(204)
    }))
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    return `tcp://127.0.0.1:${(server.address() as AddressInfo).port}`
  }

  stop() {
    this.server?.closeAllConnections()
    this.server?.close()
  }
}
