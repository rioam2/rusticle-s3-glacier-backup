# Rusticle UI design

- [tokens.css](tokens.css): colors, type, spacing, edges and motion.
- [boards/](boards): one static HTML file per board. Open them in a browser; the markup holds the exact sizes, icons and wording.

Exported on 2026-12-19 from the "Rusticle UI" project in Claude Design, version `1797711995-d77e`. Change the design there and export again; don't edit the board files.

## Which document wins

- **Behavior:** the [spec](../specs/2026-12-19-rusticle-design.md), the decision records and the ticket.
- **Layout, look and wording:** the boards, using the terms in [GLOSSARY.md](../../GLOSSARY.md).
- **Where they disagree:** apply [Corrections](#corrections). If you find a new conflict, follow the spec and report it in the ticket.

Names, dates, sizes, prices, limits and commands on the boards are sample data.

## Building a screen

1. Find its boards in the [index](#boards). A `b` board holds the other states of the same screen, and a `p` board is the phone layout.
2. Read the [corrections](#corrections) for those boards.
3. Build it from the tokens and the shared components in `ui/src`. They cover DS-2 to DS-5, and `/components.html` shows them in every state.
4. Hide controls for features that aren't built yet.

The screen is done when every state on its boards is built or is listed in the ticket as belonging to a later one.

The boards repeat inline styles and load fonts from Google. In the app, use the tokens and shared components, and bundle the fonts: Source Serif 4, IBM Plex Sans and IBM Plex Mono (SIL OFL 1.1). [ADR 0007](../adr/0007-preact-and-server-sent-events.md) covers the framework, the build and live updates.

## Rules

**Status**

- Every status has an icon, a word and a color. Color is never the only signal.
- Unknown, disabled and "with warnings" never look healthy.
- Old data shows its date and a refresh button. Failed reads keep the last known value.

**Messages and actions**

- An error says what happened, whether stored data is safe, and what to do next, in that order.
- A disabled control shows its reason as text beside it.
- Destructive dialogs list the consequences before the buttons. The safe button gets the initial focus, and the destructive one names its action.
- Deleting a plan together with its snapshots also needs the plan name typed (C-6). Other dialogs need no typing.

**Accessibility**

- Text contrast is at least 4.5:1, and control borders at least 3:1. Touch targets are at least 44px.
- Everything works by keyboard, with a visible focus ring and a skip link. Escape closes dialogs and menus and returns focus to the button that opened them.
- Page errors take focus. Field errors are linked with `aria-describedby`. Live regions announce step and progress changes.
- Every chart has a table version.
- Reduced motion makes all motion instant.

**Narrow screens**

- Below 720px the navigation collapses under the mark, and setup steps become a counter.
- Wide tables scroll inside their own box.

## Corrections

The boards show these wrongly or incompletely. Build the right-hand column.

| Boards | Shown | Build |
|---|---|---|
| D-1, D-2b, D-5b | Only one restore at a time; Restore is disabled meanwhile | Several restores thaw together and download one at a time. A waiting restore names the one ahead of it |
| D-5, D-5b, D-6b | The user creates an IAM user and policy for the restore key | Terraform already created the restore user. Show the commands that create and delete its access key |
| D-1p, D-6, D-6b, DS-5 | After a restart, a thawing restore needs the key at once | Thaw progress continues with the backup key. Ask for the restore key only when it is needed: to download, extend the window or send remaining thaw requests |
| C-2b, C-4, C-4b | A moved folder is excluded at once and has no backups until the new plan's first upload ends | The first plan keeps backing it up until the new plan's first successful backup. Show the exclusion as pending |
| A-3, A-4b, B2-Overview, B2-Phone, C-1, C-2b, DS-5 | A missing source folder is retried three times | A missing source isn't retried. Retries apply to failures that they can fix |
| C-3, C-3b | The short-retention warning appears with the default rules | Warn only when no rule keeps snapshots as long as the class's minimum charge |
| C-6 | Deleting a plan removes its run history | Run history is kept for a year |
| B-1, B-1b, B-1p | The user picks between new and existing repositories | Rusticle checks AWS first and offers only the choices that fit, including recovery |
| B-1, B-1b, B-1p, DS-4 | The connection test writes and reads back a test object | It never writes. Its last check confirms that the repositories are new and empty |
| B-1b | Unassigned snapshots can be attached to plans | They stay unassigned |
| E-1 | Two reasons for the larger billed size | Three, shown separately: locked data, data awaiting expiry, and unused data in partly used packs |
| E-2, E-2b | Webhook presets for ntfy and Discord | One documented JSON body, and no format choice |
| E-2, E-2b | The settings block is TOML | It is versioned JSON, as on B-1 |
| E-2, E-2b | A shorter list of alerts | Every event in the spec's [Alerts](../specs/2026-12-19-rusticle-design.md#alerts) section |
| A-1 | No way to sign out on desktop | An account button beside the bell opens a small menu with "Signed in as admin" and Sign out. The phone keeps both in the menu under the mark, as on A-1p |
| A-1, B-2 | Every ended session says it ended after 12 hours with no activity | Say so only if that is the reason. A restart also signs everyone out |
| A-2b, C-2, DS-2 | A disabled plan is called "paused" | Say "disabled". A paused plan is one brought back by recovery |

## Screens still to design

Design these before starting their tickets:

- Recovery during setup (#35)
- The checklist for resuming recovered plans (#36)
- Another install took over, or a copied config folder was found (#23)

## Open questions

The boards add these, and the spec doesn't cover them. The owner decides before the ticket is built.

| Question | Boards | Ticket |
|---|---|---|
| ~~Does the connection test write a test object?~~ **Decided 2026-12-22: no, never.** In a locked bucket it couldn't be removed until its lock ends. The test makes only harmless requests, and says that a missing write permission may only show at the first backup | B-1, B-1b, B-1p, DS-4 | #13 |
| ~~Can a folder belong to only one plan?~~ **Decided 2026-12-26: yes, only one.** A folder inside or around another plan's folder counts as the same folder, because its files would be stored twice. The picker names the plan that has it | C-3, C-3b | #15 |
| ~~How does the overview show the settings copy?~~ **Decided 2027-01-02: as built, without a board.** A section under Protection says when the last good copy was saved. "Up to date" is blue, because green is only for success and current data. Problems show in the banner and under the bell, like all others | None | #22 |
| Is the restore key refused on phones? The backup key can be entered there during setup | D-1p, D-5b | #30 |
| Does a finished restore check every file against the snapshot, as the page claims? | D-1p, D-6b | #30 |
| Are these in scope: the cost of each plan in every class, the dates when billed size drops, and the unusual growth notice? | E-1, E-1b | #45 |

## Boards

| Board | Shows | Tickets |
|---|---|---|
| [B2-Identity](boards/B2-Identity.html) | Mark, wordmark and icon set | #50 |
| [DS-1](boards/DS-1-Tokens.html) | Tokens | #50 |
| [DS-2](boards/DS-2-Status.html) | Status language | #50 |
| [DS-3](boards/DS-3-Controls.html) | Buttons, fields, navigation, folder picker | #50 |
| [DS-4](boards/DS-4-Data-and-feedback.html) | Tables, progress, banners, log, charts, dialog | #50 |
| [DS-5](boards/DS-5-Patterns.html) | Confirmation, estimate, secret entry, stale data, errors | #50 |
| [DS-6](boards/DS-6-Size-breakdown.html) | Size breakdown component | #51 |
| [A-1](boards/A-1-App-frame.html), [A-1p](boards/A-1p-App-frame-phone.html) | App frame | #50 |
| [B2-Overview](boards/B2-Overview.html), [B2-Phone](boards/B2-Phone.html) | Overview with a late plan | #21 |
| [A-2](boards/A-2-Overview-healthy.html), [A-2b](boards/A-2b-Overview-states.html) | Overview, healthy and other states | #21 |
| [A-3](boards/A-3-Runs.html) | Run history | #16, #17 |
| [A-4](boards/A-4-Run-detail.html), [A-4b](boards/A-4b-Run-detail-states.html) | Run detail | #15, #16, #19, #20, #37, #38 |
| [B-1](boards/B-1-Setup.html), [B-1b](boards/B-1b-Setup-states.html) | Setup | #12, #13, #14, #34 |
| [B-2](boards/B-2-Sign-in.html), [B-1p](boards/B-1p-Setup-and-sign-in-phone.html) | Sign in; setup and sign in on a phone | #12, #13, #24 |
| [C-1](boards/C-1-Plan-list.html), [C-1p](boards/C-1p-Plans-phone.html) | Plan list; plans on a phone | #15, #17, #29 |
| [C-2](boards/C-2-Plan-detail.html), [C-2b](boards/C-2b-Plan-detail-states.html) | Plan detail | #15, #17, #40, #41 |
| [C-3](boards/C-3-Plan-form.html), [C-3b](boards/C-3b-Plan-form-states.html) | Create or edit a plan | #15, #17, #26, #37, #38, #39 |
| [C-4](boards/C-4-Move-subfolder.html), [C-4b](boards/C-4b-Move-subfolder-states.html) | Move a subfolder | #40 |
| [C-5](boards/C-5-Change-storage-class.html), [C-5b](boards/C-5b-Change-class-states.html) | Change storage class | #41 |
| [C-6](boards/C-6-Delete-plan.html) | Delete plan | #29 |
| [D-1](boards/D-1-Snapshot-list.html), [D-1p](boards/D-1p-Snapshots-phone.html) | Snapshot list; snapshots and restore on a phone | #28, #29, #30, #32 |
| [D-2](boards/D-2-Browse-snapshot.html), [D-2b](boards/D-2b-Browse-states.html) | Browse a snapshot | #28, #42, #44, #51 |
| [D-3](boards/D-3-Compare.html), [D-3b](boards/D-3b-Compare-states.html) | Compare | #43 |
| [D-4](boards/D-4-Delete-snapshot.html) | Delete snapshot | #29 |
| [D-5](boards/D-5-Start-restore.html), [D-5b](boards/D-5b-Start-restore-states.html) | Start a restore | #30, #31, #32, #44 |
| [D-6](boards/D-6-Restore-progress.html), [D-6b](boards/D-6b-Restore-states.html) | Restore progress | #30, #32, #33 |
| [E-1](boards/E-1-Storage-and-cost.html), [E-1b](boards/E-1b-Storage-states.html), [E-1p](boards/E-1p-Storage-and-Settings-phone.html) | Storage and cost; storage and settings on a phone | #45, #18 |
| [E-2](boards/E-2-Settings.html), [E-2b](boards/E-2b-Settings-states.html) | Settings | #13, #16, #18, #26, #37, #38 |
| [E-2c](boards/E-2c-Settings-dialogs.html) | Backup key, admin password and recovery kit dialogs | #14, #24 |
