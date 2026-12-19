import { execSync } from 'node:child_process'

/** Builds the service with the current UI, and fetches the pinned rustic. */
export default function build() {
  const run = (command: string) => execSync(command, { cwd: '..', stdio: ['ignore', 'inherit', 'inherit'] })
  execSync('npm run build -- --logLevel warn', { stdio: ['ignore', 'ignore', 'inherit'] })
  run('go build -o bin/rusticle .')
  run('test -x bin/rustic || scripts/fetch-rustic.sh "$(go env GOOS)-$(go env GOARCH)" bin/rustic')
}
