## Agent skills

### Issue tracker

Issues and specs live in this repo's GitHub Issues, via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.

### UI design

Before building or changing any screen, read `docs/design/README.md`: tokens, component rules, the boards for each ticket, and corrections where the boards are wrong. Build it with Preact and send live updates as server-sent events, following `docs/adr/0007-preact-and-server-sent-events.md`.
