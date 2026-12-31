import { Fragment, type ComponentChildren } from 'preact'
import { useId, useRef, useState } from 'preact/hooks'
import { Button } from './controls'
import { Progress } from './data'
import { Icon, Mark, Wordmark, type IconName } from './icons'
import { StatusChip, type Status } from './status'

export type Section = { name: string; href: string; /** Dimmed and not a link, as during setup. */ blocked?: boolean }
/** Each section has its own address, which the service answers with this same page. */
export const sections = [
  { name: 'Overview', href: '/' },
  { name: 'Runs', href: '/runs' },
  { name: 'Plans', href: '/plans' },
  { name: 'Settings', href: '/settings' },
]

export type AttentionItem = { title: string; text: string; action?: { label: string; href: string } }
export type RunningItem = {
  title: string
  status: Extract<Status, 'running' | 'thawing' | 'stalled'>
  /** On the button, such as "Restore · Photos · thawing 58%". */
  summary: string
  progress: string
  percent?: number
  elapsed?: string
  estimate?: string
  href: string
}

type FrameProps = {
  /** Without sections that can be opened or a way to sign out, the phone has no menu. */
  sections?: Section[]
  /** The name of the current section. */
  current?: string
  /** Leave it out while nobody is signed in, and the bell is hidden. */
  attention?: AttentionItem[]
  running?: RunningItem[]
  /** Set while the connection is lost. See useLive. */
  lostAt?: Date | null
  plainHttp?: boolean
  onSignOut?: () => void
  children: ComponentChildren
}

const popover =
  'absolute inset-auto my-2 max-w-[calc(100vw-2*var(--space-12))] rounded-control border border-line bg-raised text-text shadow-overlay ' +
  'transition-panel starting:open:opacity-0 [position-area:block-end_span-inline-start] [position-try-fallbacks:flip-inline] ' +
  'not-supports-[position-area:block-end]:top-15 not-supports-[position-area:block-end]:right-3'
const popoverItem = 'flex gap-x-3 gap-y-2 border-t border-line px-4 py-3'
const iconButton =
  'relative size-touch cursor-pointer place-items-center rounded-control border transition-fast hover:bg-raised'

const runIcons: Record<RunningItem['status'], IconName> = { running: 'play', thawing: 'droplet', stalled: 'pause' }

export function Frame({
  sections = [],
  current = '',
  attention,
  running = [],
  lostAt,
  plainHttp = location.protocol === 'http:',
  onSignOut,
  children,
}: FrameProps) {
  const [menuOpen, setMenuOpen] = useState(false)
  const menuButton = useRef<HTMLButtonElement>(null)
  const id = useId()
  const lost = lostAt !== undefined
  const hasMenu = !!onSignOut || sections.some((s) => !s.blocked)
  return (
    <div class="flex min-h-full flex-col">
      <a
        class="type-button absolute top-2 left-2 z-1 rounded-control bg-action px-4 py-3 text-on-action underline not-focus:sr-only"
        href={`#${id}-content`}
      >
        Skip to content
      </a>
      {/* oxlint-disable-next-line jsx-a11y/no-static-element-interactions -- only catches Escape from the menu inside it */}
      <header
        class="flex flex-wrap items-center justify-end gap-x-3 gap-y-2 border-b border-line px-10 py-2.5 max-desktop:gap-2.5 max-desktop:px-3"
        onKeyDown={(e) => {
          if (e.key !== 'Escape' || !menuOpen) return
          setMenuOpen(false)
          menuButton.current?.focus()
        }}
      >
        {hasMenu && (
          <button
            ref={menuButton}
            class={`${iconButton} hidden max-desktop:grid ${menuOpen ? 'border-text' : 'border-field'}`}
            type="button"
            aria-label="Menu"
            aria-expanded={menuOpen}
            aria-controls={`${id}-nav`}
            onClick={() => setMenuOpen(!menuOpen)}
          >
            <Mark open={menuOpen} />
          </button>
        )}
        <a
          class={`flex min-h-touch items-center gap-2.5 max-desktop:mr-auto ${sections.length ? 'mr-4' : 'mr-auto'}`}
          href="/"
        >
          <Mark class={hasMenu ? 'max-desktop:hidden' : ''} />
          <Wordmark />
        </a>
        {sections.length > 0 && (
          // oxlint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-noninteractive-element-interactions -- only catches clicks on the links inside it, which the keyboard makes too
          <nav
            id={`${id}-nav`}
            aria-label="Main"
            class={`mr-auto max-desktop:order-2 max-desktop:-mx-3 max-desktop:-mb-2.5 max-desktop:basis-[calc(100%+2*var(--space-12))] max-desktop:border-t max-desktop:border-line ${menuOpen ? '' : 'max-desktop:hidden'}`}
            onClick={(e) => {
              if ((e.target as Element).closest('a')) setMenuOpen(false)
            }}
          >
            <NavLinks items={sections} current={current} listOnPhone />
            {onSignOut && (
              <p class="flex items-center px-4 text-muted desktop:hidden">
                Signed in as admin
                <Button kind="link" onClick={onSignOut}>
                  Sign out
                </Button>
              </p>
            )}
          </nav>
        )}
        {/* Both are removed while the connection is lost, because their numbers may be wrong. */}
        {!lost && running.length > 0 && <RunningNow runs={running} hiddenOnPhone={menuOpen} />}
        {!lost && attention && <Attention items={attention} />}
        {onSignOut && <Account onSignOut={onSignOut} />}
      </header>
      <div role="status">
        {lost && (
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-warn/55 bg-warn/14 px-10 py-2.5 max-desktop:px-3">
            <Icon name="warning" size={20} class="text-warn" />
            <p class="flex-[1_1_220px]">
              <b>Lost connection to Rusticle.</b>{' '}
              {lostAt &&
                `Showing what was on screen at ${lostAt.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}. `}
              Nothing is lost on the server. Reconnecting…
            </p>
            <Button onClick={() => location.reload()}>Reload page</Button>
          </div>
        )}
      </div>
      <main
        id={`${id}-content`}
        class="mx-auto w-full max-w-page flex-1 px-10 pt-8 pb-10 outline-none max-desktop:px-3 max-desktop:pt-6 max-desktop:pb-8"
        tabIndex={-1}
      >
        {children}
      </main>
      {plainHttp && (
        <footer class="flex gap-2.5 border-t border-line px-10 py-3.5 text-muted max-desktop:px-3">
          <Icon name="info" size={18} class="mt-0.5" />
          <p>
            Plain HTTP on your local network. Keep this app off the internet, and do not type a restore key over a
            network you do not trust.
          </p>
        </footer>
      )}
    </div>
  )
}

function NavLinks({ items, current, listOnPhone }: { items: Section[]; current: string; listOnPhone?: boolean }) {
  const phone = listOnPhone
    ? 'max-desktop:min-h-13 max-desktop:border-b max-desktop:border-l-3 max-desktop:border-b-line max-desktop:px-4 max-desktop:py-0'
    : ''
  const look = ({ name, blocked }: Section) =>
    `flex min-h-touch items-center border-b-2 px-0.5 pt-0.5 transition-fast ${phone} ${
      blocked
        ? 'cursor-not-allowed border-transparent text-dim'
        : name === current
          ? 'border-brand font-semibold'
          : 'border-transparent text-muted hover:text-text'
    }`
  return (
    <ul class={`flex flex-wrap gap-x-5.5 ${listOnPhone ? 'max-desktop:block' : ''}`}>
      {items.map((item) => (
        <li key={item.name}>
          {item.blocked ? (
            // oxlint-disable-next-line jsx-a11y/anchor-is-valid -- a disabled link has no address
            <a class={look(item)} role="link" aria-disabled="true">
              {item.name}
            </a>
          ) : (
            <a class={look(item)} href={item.href} aria-current={item.name === current ? 'page' : undefined}>
              {item.name}
            </a>
          )}
        </li>
      ))}
    </ul>
  )
}

/** The parts of one page, such as a plan's snapshots, history and size. */
export function Tabs({ label, items, current }: { label: string; items: Section[]; current: string }) {
  return (
    <nav class="border-b border-line [&_a]:-mb-px" aria-label={label}>
      <NavLinks items={items} current={current} />
    </nav>
  )
}

/** The way to this page. here is the page itself, unless its heading follows. */
export const Crumbs = ({ trail, here }: { trail: { name: string; href: string }[]; here?: string }) => (
  <nav aria-label="Breadcrumb" class="-mb-2 flex flex-wrap items-center gap-x-2">
    {trail.map(({ name, href }) => (
      <Fragment key={href}>
        <a
          class="inline-flex min-h-touch items-center wrap-anywhere text-muted underline underline-offset-3"
          href={href}
        >
          {name}
        </a>
        <span class="text-muted" aria-hidden="true">
          /
        </span>
      </Fragment>
    ))}
    {here && <span class="wrap-anywhere">{here}</span>}
  </nav>
)

// The browser closes popovers with Escape or a click elsewhere, and returns focus to the button.

function RunningNow({ runs, hiddenOnPhone }: { runs: RunningItem[]; hiddenOnPhone: boolean }) {
  const id = useId()
  return (
    <div
      class={`max-desktop:order-1 max-desktop:basis-full max-desktop:border-t max-desktop:border-line max-desktop:pt-2.5 ${hiddenOnPhone ? 'max-desktop:hidden' : ''}`}
    >
      <button
        class="type-label inline-flex min-h-touch cursor-pointer items-center gap-2 rounded-control border border-info/55 bg-info/14 px-4 text-info hover:border-info"
        type="button"
        popovertarget={id}
      >
        <Icon name={runIcons[runs[0].status]} />
        {runs.length === 1 ? runs[0].summary : `${runs.length} running`}
      </button>
      <div id={id} class={`${popover} w-[380px]`} popover="auto" role="dialog" aria-label="Running now">
        <h2 class="type-button px-4 py-3">Running now · {runs.length}</h2>
        {runs.map((run) => (
          <div key={run.title} class={`${popoverItem} flex-col`}>
            <div class="flex items-center justify-between gap-2">
              <p>{run.title}</p>
              <StatusChip status={run.status} />
            </div>
            <Progress label={run.progress} percent={run.percent} end={run.elapsed} note={run.estimate} />
            <div>
              <Button href={run.href}>Open run</Button>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

function Attention({ items }: { items: AttentionItem[] }) {
  const id = useId()
  const count = items.length
  return (
    <div>
      <button
        class={`${iconButton} grid border-field`}
        type="button"
        popovertarget={id}
        aria-label={count ? `Needs attention: ${count} ${count === 1 ? 'item' : 'items'}` : 'Nothing needs attention'}
      >
        <Icon name="bell" size={20} />
        {count > 0 && (
          <span class="type-caption absolute -top-1.5 -right-1.5 min-w-5 rounded-[10px] bg-danger px-[5px] py-0.5 font-semibold text-on-action">
            {count}
          </span>
        )}
      </button>
      <div id={id} class={`${popover} w-[380px]`} popover="auto" role="dialog" aria-label="Needs attention">
        <h2 class="type-button px-4 py-3">Needs attention · {count}</h2>
        {items.map(({ title, text, action }) => (
          <div key={title} class={popoverItem}>
            <Icon name="cross" size={18} class="mt-0.5 text-danger" />
            <div>
              <p>
                <b>{title}</b>
              </p>
              <p class="text-muted">{text}</p>
              {action && (
                <div class="mt-3">
                  <Button kind="primary" href={action.href}>
                    {action.label}
                  </Button>
                </div>
              )}
            </div>
          </div>
        ))}
        <p class="border-t border-line px-4 py-3 text-muted">
          {count ? 'Nothing else needs attention.' : 'Nothing needs attention.'}
        </p>
      </div>
    </div>
  )
}

/** The phone has the same in its menu. */
function Account({ onSignOut }: { onSignOut: () => void }) {
  const id = useId()
  return (
    <div class="max-desktop:hidden">
      <button class={`${iconButton} grid border-field`} type="button" popovertarget={id} aria-label="Account">
        <Icon name="account" size={20} />
      </button>
      <div id={id} class={`${popover} w-max`} popover="auto" role="dialog" aria-label="Account">
        <h2 class="type-button px-4 py-3">Signed in as admin</h2>
        <div class={popoverItem}>
          <Button onClick={onSignOut}>Sign out</Button>
        </div>
      </div>
    </div>
  )
}
