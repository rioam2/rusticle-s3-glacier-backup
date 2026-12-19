import type { ComponentChildren } from 'preact'
import { useEffect, useId, useRef } from 'preact/hooks'
import { Actions, Button } from './controls'
import { Details } from './data'
import css from './feedback.module.css'
import { Icon } from './icons'
import tones from './status.module.css'

const bannerIcons = { ok: 'check', info: 'info', warn: 'warning', danger: 'cross' } as const

/**
 * An error says what happened, whether stored data is safe and what to do next, in that order.
 * Set takeFocus for the error that a whole page is about.
 */
export function Banner({ tone, title, children, actions, takeFocus }: {
  tone: keyof typeof bannerIcons; title: string; children?: ComponentChildren; actions?: ComponentChildren; takeFocus?: boolean
}) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => { if (takeFocus) ref.current?.focus() }, [takeFocus])
  return (
    <div ref={ref} class={`${css.banner} ${tones[tone]}`} role={tone === 'danger' ? 'alert' : 'status'} tabIndex={takeFocus ? -1 : undefined}>
      <Icon name={bannerIcons[tone]} size={20} />
      <div>
        <p class={css.title}>{title}</p>
        {children && <div class={css.text}>{children}</div>}
        {actions && <div class={css.bannerActions}><Actions>{actions}</Actions></div>}
      </div>
    </div>
  )
}

/** Goes at the top of a form that was refused. Each error also shows at its field. */
export function ErrorSummary({ title, errors }: { title: string; errors: { fieldId: string; message: string }[] }) {
  return (
    <Banner tone="danger" title={title} takeFocus>
      <ul>
        {errors.map(({ fieldId, message }) => (
          <li key={fieldId}><a class={css.errorLink} href={`#${fieldId}`} onClick={(e) => {
            e.preventDefault()
            document.getElementById(fieldId)?.focus()
          }}>{message}</a></li>
        ))}
      </ul>
    </Banner>
  )
}

/** A modal dialog. Escape closes it, and focus returns to what opened it. Keep it mounted and change open. */
export function Dialog({ open, title, onClose, children }: { open: boolean; title: string; onClose: () => void; children: ComponentChildren }) {
  const ref = useRef<HTMLDialogElement>(null)
  const heading = useId()
  useEffect(() => {
    if (open) ref.current?.showModal()
    else ref.current?.close()
  }, [open])
  return <dialog ref={ref} class={css.dialog} aria-labelledby={heading} onClose={onClose}><h2 id={heading}>{title}</h2>{children}</dialog>
}

/** Lists the consequences before the buttons. The safe button comes first and has the focus. */
export function ConfirmDialog({ open, title, consequences, children, note, keep, action, busy, disabledReason, onClose, onConfirm }: {
  open: boolean
  title: string
  consequences: [string, string][]
  /** Choices to make before confirming. */
  children?: ComponentChildren
  note?: string
  /** Names the safe choice, such as "Keep snapshot". */
  keep: string
  /** Names what will be done, such as "Delete snapshot". */
  action: string
  busy?: boolean
  disabledReason?: string
  onClose: () => void
  onConfirm: () => void
}) {
  return (
    <Dialog open={open} title={title} onClose={onClose}>
      <Details rows={consequences} />
      {children}
      <div class={css.confirm}>
        {note && <span>{note}</span>}
        <Button autoFocus onClick={onClose}>{keep}</Button>
        <Button kind="dangerFinal" busy={busy} disabledReason={disabledReason} onClick={onConfirm}>{action}</Button>
      </div>
    </Dialog>
  )
}
