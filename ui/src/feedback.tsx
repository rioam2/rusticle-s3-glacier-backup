import type { ComponentChildren } from 'preact'
import { useEffect, useId, useRef } from 'preact/hooks'
import { Actions, Button } from './controls'
import { Details } from './data'
import { Icon } from './icons'
import { tones } from './status'

const bannerIcons = { ok: 'check', info: 'info', warn: 'warning', danger: 'cross' } as const

/**
 * An error says what happened, whether stored data is safe and what to do next, in that order.
 * Set takeFocus for the error that a whole page is about.
 */
export function Banner({
  tone,
  title,
  children,
  actions,
  takeFocus,
}: {
  tone: keyof typeof bannerIcons
  title: string
  children?: ComponentChildren
  actions?: ComponentChildren
  takeFocus?: boolean
}) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (takeFocus) ref.current?.focus()
  }, [takeFocus])
  return (
    <div
      ref={ref}
      class={`flex gap-3 rounded-control border border-tone/55 bg-tone/10 px-4 py-3.5 ${tones[tone]}`}
      role={tone === 'danger' ? 'alert' : 'status'}
      tabIndex={takeFocus ? -1 : undefined}
    >
      <Icon name={bannerIcons[tone]} size={20} class="mt-px text-tone" />
      <div class="min-w-0 flex-1">
        <p class="font-semibold">{title}</p>
        {children && <div class="wrap-anywhere text-muted">{children}</div>}
        {actions && (
          <div class="mt-3">
            <Actions>{actions}</Actions>
          </div>
        )}
      </div>
    </div>
  )
}

/** Says beside a button that it worked. */
export const Done = ({ children }: { children: string }) => (
  <span class="inline-flex items-center gap-1.5 text-ok">
    <Icon name="check" />
    {children}
  </span>
)

/** For a section of the settings that the service did not send. */
export const Unread = ({ title, onRetry }: { title: string; onRetry: () => void }) => (
  <Banner tone="danger" title={title} takeFocus actions={<Button onClick={onRetry}>Try again</Button>}>
    Your stored backups are not affected. Check that the container is running and read its log.
  </Banner>
)

/** Goes at the top of a form that was refused. Each error also shows at its field. */
export function ErrorSummary({ title, errors }: { title: string; errors: { fieldId: string; message: string }[] }) {
  return (
    <Banner tone="danger" title={title} takeFocus>
      <ul>
        {errors.map(({ fieldId, message }) => (
          <li key={fieldId}>
            <a
              class="inline-flex min-h-touch items-center underline"
              href={`#${fieldId}`}
              onClick={(e) => {
                e.preventDefault()
                document.getElementById(fieldId)?.focus()
              }}
            >
              {message}
            </a>
          </li>
        ))}
      </ul>
    </Banner>
  )
}

/** A modal dialog. Escape closes it, and focus returns to what opened it. Keep it mounted and change open. */
export function Dialog({
  open,
  title,
  onClose,
  children,
}: {
  open: boolean
  title: string
  onClose: () => void
  children: ComponentChildren
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const heading = useId()
  useEffect(() => {
    if (open) ref.current?.showModal()
    else ref.current?.close()
  }, [open])
  return (
    <dialog
      ref={ref}
      aria-labelledby={heading}
      onClose={onClose}
      class="m-auto w-[620px] max-w-[calc(100vw-2*var(--space-12))] rounded-control border border-line bg-raised p-6 text-text shadow-overlay transition-panel backdrop:bg-scrim starting:open:opacity-0 [&>*+*]:mt-3"
    >
      <h2 id={heading}>{title}</h2>
      {children}
    </dialog>
  )
}

/** Lists the consequences before the buttons. The safe button comes first and has the focus. */
export function ConfirmDialog({
  open,
  title,
  consequences,
  children,
  note,
  keep,
  action,
  busy,
  disabledReason,
  onClose,
  onConfirm,
}: {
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
      <div class="flex flex-wrap items-center justify-end gap-3 border-t border-line pt-4">
        {note && <span class="mr-auto text-muted">{note}</span>}
        <Button
          // oxlint-disable-next-line jsx-a11y/no-autofocus -- a dialog has to take the focus, and this is the safe choice
          autoFocus
          onClick={onClose}
        >
          {keep}
        </Button>
        <Button kind="dangerFinal" busy={busy} disabledReason={disabledReason} onClick={onConfirm}>
          {action}
        </Button>
      </div>
    </Dialog>
  )
}
