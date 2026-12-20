---
status: accepted
---

# Build the UI with Preact and send live updates as server-sent events

Every screen is built the same way: Preact components in TypeScript, built by Vite into static files that are embedded in the Go binary. Preact was the owner's choice. Node is needed only to build, so the UI adds no process to the container.

The server pushes live updates, such as run progress, logs and restore status, as server-sent events. They arrive at once, need no library on either side, and the browser reconnects by itself. Nothing needs to travel the other way on that connection: actions are normal API requests.

## Considered Options

- **Svelte.** The boards' HTML would carry over almost unchanged, but fewer contributors know it.
- **React.** The most contributors and component libraries, but a larger download for the same way of writing components.
- **Go templates with htmx.** No Node build, but the folder picker, plan form, charts and restore flow would need much hand-written JavaScript.
- **Polling.** Nothing to clean up on the server, but updates arrive late and unchanged data is requested again and again.
- **WebSockets.** Need a Go library, and their second direction has no use here.

## Consequences

Rules for the UI build:

- Style components with Tailwind utilities. The theme in `ui/src/base.css` is built from `docs/design/tokens.css` and removes Tailwind's own colors, sizes and breakpoints, so only token values have a class.
- Spacing classes count in steps of 4px, so `p-4` is the 16px token. Text uses the `type-*` classes, one for each type token. `max-desktop:` is below 720px.
- Write class names out in full. Tailwind doesn't find names that are put together from parts.
- Bundle the fonts from the `@fontsource` packages `source-serif-4`, `ibm-plex-sans` and `ibm-plex-mono`. The `@fontsource-variable` packages use other family names, which don't match the tokens.
- Set Vite's `build.assetsInlineLimit` to 0. Otherwise small icons become `data:` addresses, which the service's content security policy blocks.
- Copy board markup into components, and replace its inline styles with these classes.

Rules for live updates:

- Each page opens at most one stream, and closes it while the page is hidden. Over plain HTTP a browser allows six connections to one site, so six visible pages with a stream each block a seventh.
- The server does work for live updates only while a stream is open, and stops when the last one closes. This is how the spec's rule that live updates stop when no browser is connected is met.
- A new stream starts with the current state, so a reconnecting page needs no history.
- Streams send the current state every few seconds, so broken connections are noticed on both sides. It must be a real message, because pages can't see comment lines. A page that hears nothing for longer reconnects. They also send `X-Accel-Buffering: no`, which keeps nginx from holding updates back.
- Streams end when the service shuts down. Otherwise an open page holds up shutdown until its five-second limit.
- Streams need a signed-in session like the rest of the API, and end when that session does.
