# Contributing

## Propose a change

- **For a bug or an idea,** open an [issue](https://github.com/rioam2/rusticle-s3-glacier-backup/issues) first, so that we agree on the change before you build it. Report a vulnerability [privately](SECURITY.md) instead.
- **For a change,** open a pull request against `main` from your own branch or fork. Keep it to one topic, add a test for new behavior, and update the docs that it makes wrong.
- Write commit messages as [Conventional Commits](https://www.conventionalcommits.org), such as `fix: accept the backup key when AWS hides its permissions`.
- Use the words in the [glossary](GLOSSARY.md). The [decision records](docs/adr) and the [design](docs/specs/2026-12-19-rusticle-design.md) explain why things are as they are. Before you change a screen, read the [UI design](docs/design/README.md).

## Build and test

You need Go, Node, [pnpm](https://pnpm.io/installation), Git, curl and jq. [Develop and test](README.md#develop-and-test) has their versions, how to run Rusticle without Docker, and the checks that need more tools, such as Terraform or Docker. The UI in `ui/` uses pnpm. Don't use npm, which would ignore the lockfile.

These are the quick checks that CI also runs. Start with the UI, because it is embedded in the Go program:

```sh
cd ui
pnpm install --frozen-lockfile
pnpm run check && pnpm run build
pnpm run lint && pnpm run format:check
pnpm test    # browser tests, which need Google Chrome
cd ..
test -z "$(gofmt -l .)"
go vet -tags container,s3 ./...
go test -race -count=1 ./...
scripts/scan.sh
```

[checks.yml](.github/workflows/checks.yml) shows everything that CI runs. A job that you add there blocks merging automatically if it fails.

## Database migrations

To change the database, add a file with the next number to [internal/service/migrations](internal/service/migrations). They run in the order of their names, and each database remembers how many it has. Never edit, remove, rename or reorder one that is on `main`, because installs that already ran it would not run it again.

## Release

Only maintainers can release. Publishing a release on GitHub starts [release.yml](.github/workflows/release.yml), which nothing else can start:

```sh
gh release create v0.1.0-beta.1 --target main --prerelease --generate-notes
```

It refuses a release that isn't marked as a pre-release or whose tag doesn't look like this one. Then it runs every check, builds the image for amd64 and arm64, pushes it to `ghcr.io/rioam2/rusticle` under its version, and tests it on both kinds of processor as a user pulls it. Only then does the `beta` tag move, which installs follow. If a job fails, installs keep the previous beta.

GitHub makes a new package private. So at the first release, the two `verify` jobs fail until you make the package public in its settings. Then run the failed jobs again.

Every release stays a beta until a large restore from Deep Archive has succeeded on real AWS ([issue #49](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/49)). There is no `latest` tag until then.

## Secrets and personal data

`scripts/scan.sh` checks every commit on your branch, including its message, for secrets, AWS account IDs, email addresses and paths inside a home folder. A value stays in the history even if a later commit removes it, so rewrite the commit instead.

[.gitleaks.toml](.gitleaks.toml) allows only these email addresses:

- any address that ends in `@example.com`
- any address that starts with `noreply@`
- `agent@rusticle.rusticle.docker.internal`, the commit author in the development sandbox

Everything else is refused, including GitHub's private addresses that end in `@users.noreply.github.com`. A `Co-authored-by` line with one fails the scan, so leave such lines out. In examples, use `123456789012` as the account ID.
