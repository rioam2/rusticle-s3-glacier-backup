import type { ComponentChildren } from 'preact'
import { useId, useRef, useState } from 'preact/hooks'
import { Button } from './controls'
import { Progress } from './data'
import css from './frame.module.css'
import { Icon, Mark, Wordmark, type IconName } from './icons'
import { StatusChip, type Status } from './status'

export type Section = { name: string; href: string; /** Dimmed and not a link, as during setup. */ blocked?: boolean }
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
  sections: Section[]
  /** The name of the current section. */
  current: string
  attention: AttentionItem[]
  running: RunningItem[]
  /** Set while the connection is lost. See useLive. */
  lostAt?: Date | null
  plainHttp?: boolean
  onSignOut?: () => void
  children: ComponentChildren
}

const runIcons: Record<RunningItem['status'], IconName> = { running: 'play', thawing: 'droplet', stalled: 'pause' }

export function Frame({ sections, current, attention, running, lostAt, plainHttp = location.protocol === 'http:', onSignOut, children }: FrameProps) {
  const [menuOpen, setMenuOpen] = useState(false)
  const menuButton = useRef<HTMLButtonElement>(null)
  const id = useId()
  const lost = lostAt !== undefined
  return (
    <div class={`${css.frame} ${menuOpen ? css.menuOpen : ''}`}>
      <a class={css.skip} href={`#${id}-content`}>Skip to content</a>
      <header class={css.top} onKeyDown={(e) => {
        if (e.key !== 'Escape' || !menuOpen) return
        setMenuOpen(false)
        menuButton.current?.focus()
      }}>
        <button ref={menuButton} class={css.menuButton} type="button" aria-label="Menu" aria-expanded={menuOpen} aria-controls={`${id}-nav`}
          onClick={() => setMenuOpen(!menuOpen)}><Mark open={menuOpen} /></button>
        <a class={css.home} href="/"><Mark /><Wordmark /></a>
        <nav id={`${id}-nav`} aria-label="Main" onClick={(e) => { if ((e.target as Element).closest('a')) setMenuOpen(false) }}>
          <NavLinks items={sections} current={current} />
          {onSignOut && <p class={css.account}>Signed in as admin<Button kind="link" onClick={onSignOut}>Sign out</Button></p>}
        </nav>
        {/* Both are removed while the connection is lost, because their numbers may be wrong. */}
        {!lost && running.length > 0 && <RunningNow runs={running} />}
        {!lost && <Attention items={attention} />}
      </header>
      <div role="status">
        {lost && (
          <div class={css.lost}>
            <Icon name="warning" size={20} />
            <p><b>Lost connection to Rusticle.</b> {lostAt && `Showing what was on screen at ${lostAt.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}. `}Nothing is lost on the server. Reconnecting…</p>
            <Button onClick={() => location.reload()}>Reload page</Button>
          </div>
        )}
      </div>
      <main id={`${id}-content`} class={css.content} tabIndex={-1}>{children}</main>
      {plainHttp && (
        <footer class={css.notice}>
          <Icon name="info" size={18} />
          <p>Plain HTTP on your local network. Keep this app off the internet, and do not type a restore key over a network you do not trust.</p>
        </footer>
      )}
    </div>
  )
}

function NavLinks({ items, current }: { items: Section[]; current: string }) {
  return (
    <ul class={css.links}>
      {items.map(({ name, href, blocked }) => (
        <li key={name}>
          {blocked
            ? <a role="link" aria-disabled="true">{name}</a>
            : <a href={href} aria-current={name === current ? 'page' : undefined}>{name}</a>}
        </li>
      ))}
    </ul>
  )
}

/** The parts of one page, such as a plan's snapshots, history and size. */
export function Tabs({ label, items, current }: { label: string; items: Section[]; current: string }) {
  return <nav class={css.tabs} aria-label={label}><NavLinks items={items} current={current} /></nav>
}

// The browser closes popovers with Escape or a click elsewhere, and returns focus to the button.

function RunningNow({ runs }: { runs: RunningItem[] }) {
  const id = useId()
  return (
    <div class={css.running}>
      <button class={css.pill} type="button" popovertarget={id}>
        <Icon name={runIcons[runs[0].status]} />
        {runs.length === 1 ? runs[0].summary : `${runs.length} running`}
      </button>
      <div id={id} class={css.popover} popover="auto" role="dialog" aria-label="Running now">
        <h2>Running now · {runs.length}</h2>
        {runs.map((run) => (
          <div key={run.title} class={css.item}>
            <div class={css.runHead}><p>{run.title}</p><StatusChip status={run.status} /></div>
            <Progress label={run.progress} percent={run.percent} end={run.elapsed} note={run.estimate} />
            <Button href={run.href}>Open run</Button>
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
    <div class={css.attention}>
      <button class={css.bell} type="button" popovertarget={id}
        aria-label={count ? `Needs attention: ${count} ${count === 1 ? 'item' : 'items'}` : 'Nothing needs attention'}>
        <Icon name="bell" size={20} />
        {count > 0 && <span class={css.badge}>{count}</span>}
      </button>
      <div id={id} class={css.popover} popover="auto" role="dialog" aria-label="Needs attention">
        <h2>Needs attention · {count}</h2>
        {items.map(({ title, text, action }) => (
          <div key={title} class={`${css.item} ${css.problem}`}>
            <Icon name="cross" size={18} />
            <div><p><b>{title}</b></p><p>{text}</p>{action && <Button kind="primary" href={action.href}>{action.label}</Button>}</div>
          </div>
        ))}
        <p class={css.rest}>{count ? 'Nothing else needs attention.' : 'Nothing needs attention.'}</p>
      </div>
    </div>
  )
}
