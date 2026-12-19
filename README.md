# Rusticle

Rusticle will back up a NAS to AWS Glacier storage classes and restore from them, using [rustic](https://rustic.cli.rs) underneath. It is at an early stage: the container starts, shows its app frame and reports its health. It can't back anything up yet. The [design](docs/specs/2026-12-19-rusticle-design.md) describes what it will do.

Rusticle is an independent project. It is not affiliated with, or endorsed by, the rustic project.

## Run it

You need Docker with Compose. You don't need an AWS account.

```sh
docker compose up --build --wait
```

Open <http://localhost:8080>. If port 8080 is taken, put `RUSTICLE_PORT=8081` before the command. The page is only reachable from the same computer, because there is no sign-in yet.

Inside the container the port is always 8080, and the image's health check uses it. Change the published port, not `-listen`.

`docker compose down` stops it. Add `-v` to also delete its database.

## Upgrades

Before changing the database, a new version copies it to `rusticle.db.v<number>.bak` in the config folder. An older version won't start on a database that a newer one has changed. To go back:

1. Stop Rusticle.
2. Remove `rusticle.db`, and `rusticle.db-journal`, `rusticle.db-wal` and `rusticle.db-shm` if they exist. After a crash, these can hold changes that would damage the restored copy.
3. Rename the copy to `rusticle.db`.
4. Start the older version.

## Develop and test

You need Go 1.27.4 or later, Node 24 or later, Git and curl. The tests start the real service and download the pinned rustic into `bin/` on first use.

Build the UI first, because it is embedded in the Go program:

```sh
cd ui
npm ci --ignore-scripts
npm run build        # into internal/service/web/dist
npm run check        # types
npm test             # browser tests, which need Google Chrome and build everything themselves
```

Then, from the top folder:

```sh
go test ./...        # service and script tests
scripts/scan.sh      # secrets, account IDs, email addresses and personal paths in this branch's commits
```

The container tests also need Docker, and take about a minute because they watch an idle container:

```sh
docker build -t rusticle .
RUSTICLE_IMAGE=rusticle go test -tags container -count=1 -v .
```

They check health, capabilities, idle memory (under 50 MB) and that an idle service writes nothing to disk.

To run the service without Docker, use the pinned rustic, because Rusticle depends on that version's output:

```sh
scripts/fetch-rustic.sh "$(go env GOOS)-$(go env GOARCH)" bin/rustic
go run . -listen localhost:8080 -config ./config -rustic bin/rustic
```

To see UI changes as you make them, leave that running and start `npm run dev` in `ui/`. Every shared component is shown in its states at `/components.html`.

rustic's version and checksums are set in [scripts/fetch-rustic.sh](scripts/fetch-rustic.sh). The service and container tests also assert the version, so update them when you change it.

## License

[Apache-2.0](LICENSE)
