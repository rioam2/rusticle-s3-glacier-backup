# Run rustic as a separate program

The container is always on, so idle memory must be low and must not grow. Rusticle is a Go service that starts the pinned `rustic` binary for each run and reads its output, so memory used by a run is returned to the system when the process exits.

## Considered Options

- **Link `rustic_core` into a Rust service.** This gives richer progress, but peak memory and any leak stay in the always-on process, and the library documents its API as early and subject to change.
- **A Rust service that runs the `rustic` binary.** Probably slightly lower idle memory, but slower to build and likely fewer contributors.

## Consequences

Progress and data are limited to what the CLI prints, so every rustic upgrade needs its output contract re-tested. Exit codes alone can't be trusted: rustic 0.12.0 exits with 0 when it is stopped partway through a backup or restore. A backup succeeded only if the new snapshot exists, and a restore only if rustic also printed `restore done`.
