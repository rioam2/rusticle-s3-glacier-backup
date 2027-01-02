import type { ComponentChildren } from 'preact'
import { useId, useState } from 'preact/hooks'
import { Icon, type IconName } from './icons'
import { StorageClassName, storageClasses, type StorageClass } from './status'

const buttonBase =
  'inline-flex min-h-touch cursor-pointer items-center justify-center gap-2 rounded-control border type-button transition-fast ' +
  'aria-busy:cursor-progress aria-busy:opacity-85 ' +
  'disabled:cursor-not-allowed disabled:border-dashed disabled:border-line disabled:bg-transparent disabled:text-dim'

const buttonKinds = {
  primary:
    'border-action bg-action px-4 text-on-action hover:border-text hover:bg-text active:border-transparent active:bg-action-pressed',
  secondary: 'border-field px-4 text-text hover:border-muted hover:bg-raised active:bg-line',
  danger: 'border-danger/80 px-4 text-danger hover:bg-danger/10 active:border-danger active:bg-danger/14',
  /** The last step of a destructive action, inside its dialog. */
  dangerFinal: 'border-danger bg-danger px-4 text-on-action hover:border-transparent hover:bg-danger-hover',
  link: 'border-transparent px-2 text-text underline underline-offset-3 hover:text-brand',
}

/** A control with the reason why it is disabled. */
const withReason = 'inline-flex max-w-full flex-wrap items-center gap-x-4 gap-y-1 text-muted'

type ButtonProps = {
  children: ComponentChildren
  kind?: keyof typeof buttonKinds
  icon?: IconName
  type?: 'button' | 'submit'
  /** Makes it a link that looks like a button. */
  href?: string
  onClick?: () => void
  autoFocus?: boolean
  busy?: boolean
  /** The only way to disable a button, so the reason is always shown beside it. */
  disabledReason?: string
  /** Also disables it, for a reason that several buttons share: the id of the text beside them. */
  disabledBy?: string
  /** For a button that shows and hides something. */
  expanded?: boolean
}

export function Button({
  children,
  kind = 'secondary',
  icon,
  type = 'button',
  href,
  onClick,
  autoFocus,
  busy,
  disabledReason,
  disabledBy,
  expanded,
}: ButtonProps) {
  const reason = useId()
  const content = (
    <>
      {(busy || icon) && <Icon name={busy ? 'refresh' : icon!} />}
      {children}
    </>
  )
  const look = `${buttonBase} ${buttonKinds[kind]}`
  if (href && !disabledReason)
    return (
      <a class={look} href={href} onClick={onClick}>
        {content}
      </a>
    )
  const button = (
    <button
      class={look}
      type={type}
      // oxlint-disable-next-line jsx-a11y/no-autofocus -- only dialogs set it
      autoFocus={autoFocus}
      disabled={!!disabledReason || !!disabledBy}
      aria-describedby={disabledReason ? reason : disabledBy}
      aria-expanded={expanded}
      aria-busy={busy}
      aria-disabled={busy}
      onClick={busy ? (e) => e.preventDefault() : onClick}
    >
      {content}
    </button>
  )
  if (!disabledReason) return button
  return (
    <span class={withReason}>
      {button}
      <span id={reason}>{disabledReason}</span>
    </span>
  )
}

/** A row of buttons. */
export function Actions({ children }: { children: ComponentChildren }) {
  return <div class="flex flex-wrap gap-3">{children}</div>
}

const box =
  'flex min-h-touch w-full items-center rounded-control border border-field bg-surface transition-fast hover:border-muted ' +
  'has-[input:focus-visible]:focus-ring has-aria-invalid:border-danger aria-invalid:border-danger ' +
  'has-disabled:cursor-not-allowed has-disabled:border-line has-disabled:bg-ground disabled:cursor-not-allowed disabled:border-line disabled:bg-ground'

type FieldProps = {
  label: string
  /** Set it when an ErrorSummary has to link here. */
  id?: string
  hint?: string
  error?: string
  /** Replaces the hint and disables the field. */
  disabledReason?: string
}

const FieldError = ({ id, children }: { id: string; children: string }) => (
  <p id={id} class="mt-1.5 flex gap-1.5 text-danger">
    <Icon name="cross" class="mt-[3px]" />
    <span class="min-w-0 wrap-anywhere">{children}</span>
  </p>
)

function Field({
  label,
  id: ownId,
  hint,
  error,
  disabledReason,
  children,
}: FieldProps & {
  children: (control: {
    id: string
    disabled: boolean
    'aria-describedby'?: string
    'aria-invalid'?: boolean
  }) => ComponentChildren
}) {
  const generatedId = useId()
  const id = ownId ?? generatedId
  const help = disabledReason ?? hint
  const describedBy = [error && `${id}-error`, help && `${id}-help`].filter(Boolean).join(' ') || undefined
  return (
    <div class="w-full min-w-0">
      <label class="type-label mb-1.5 block" for={id}>
        {label}
      </label>
      {children({
        id,
        disabled: !!disabledReason,
        'aria-describedby': describedBy,
        'aria-invalid': error ? true : undefined,
      })}
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
      {help && (
        <p id={`${id}-help`} class="mt-1.5 text-muted">
          {help}
        </p>
      )}
    </div>
  )
}

type TextFieldProps = FieldProps & {
  value: string
  onInput?: (value: string) => void
  placeholder?: string
  unit?: string
  type?: 'text' | 'time'
  /** Hides what is typed, with a button to show it. */
  secret?: boolean
  /** The number of lines to show. */
  multiline?: number
  readOnly?: boolean
  name?: string
  autoComplete?: 'username' | 'current-password' | 'new-password' | 'off'
}

export function TextField({
  value,
  onInput,
  placeholder,
  unit,
  type = 'text',
  secret,
  multiline,
  readOnly,
  name,
  autoComplete,
  ...field
}: TextFieldProps) {
  const [shown, setShown] = useState(false)
  return (
    <Field {...field}>
      {(control) =>
        multiline ? (
          <textarea
            class={`${box} type-data resize-y px-3 py-2`}
            rows={multiline}
            spellcheck={false}
            name={name}
            value={value}
            placeholder={placeholder}
            onInput={(e) => onInput?.(e.currentTarget.value)}
            {...control}
          />
        ) : (
          <div class={box}>
            <input
              class="min-h-[42px] min-w-0 flex-1 self-stretch px-3 outline-none"
              type={(secret && !shown ? 'password' : type) as 'text'}
              name={name}
              value={value}
              placeholder={placeholder}
              autoComplete={autoComplete}
              readOnly={readOnly}
              spellcheck={!secret}
              onInput={(e) => onInput?.(e.currentTarget.value)}
              {...control}
            />
            {unit && <span class="pr-3 text-muted">{unit}</span>}
            {secret && (
              <button
                class="type-label -m-px inline-flex min-h-touch cursor-pointer items-center gap-1.5 rounded-control px-3"
                type="button"
                aria-controls={control.id}
                aria-label={`${shown ? 'Hide' : 'Show'} ${field.label}`}
                onClick={() => setShown(!shown)}
              >
                <Icon name="eye" />
                {shown ? 'Hide' : 'Show'}
              </button>
            )}
          </div>
        )
      }
    </Field>
  )
}

type Option = { value: string; label: string }

export function Select({
  value,
  options,
  onChange,
  ...field
}: FieldProps & { value: string; options: Option[]; onChange?: (value: string) => void }) {
  return (
    <Field {...field}>
      {(control) => (
        <div class="relative">
          <select
            class={`${box} select-menu cursor-pointer pr-8 pl-3`}
            value={value}
            onChange={(e) => onChange?.(e.currentTarget.value)}
            {...control}
          >
            {options.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          <Icon name="chevron" class="pointer-events-none absolute top-3.5 right-3" />
        </div>
      )}
    </Field>
  )
}

const mark =
  'grid flex-none cursor-[inherit] appearance-none place-items-center border border-field disabled:border-dashed'
const checkbox =
  `${mark} size-5 rounded-control bg-surface checked:border-action checked:bg-action ` +
  'checked:before:-mt-[3px] checked:before:h-[11px] checked:before:w-1.5 checked:before:rotate-45 checked:before:border-r-2 checked:before:border-b-2 checked:before:border-on-action'
const radio = `${mark} size-5 rounded-full bg-surface checked:before:size-2.5 checked:before:rounded-full checked:before:bg-action`
const switchLook =
  'h-6 w-11 flex-none cursor-[inherit] appearance-none rounded-control border border-field bg-line p-0.5 checked:bg-action disabled:border-dashed ' +
  'before:block before:size-4.5 before:bg-muted before:transition-fast checked:before:translate-x-5 checked:before:bg-on-action'

type ToggleProps = {
  children: ComponentChildren
  checked: boolean
  onChange?: (checked: boolean) => void
  disabledReason?: string
}

function Toggle({
  children,
  checked,
  onChange,
  disabledReason,
  look,
  state,
  input,
}: ToggleProps & {
  look: string
  state?: string
  input: { type: 'checkbox'; role?: 'switch' } | { type: 'radio'; name: string }
}) {
  const reason = useId()
  return (
    <span class={withReason}>
      <label class="inline-flex min-h-touch cursor-pointer items-center gap-2.5 text-text has-disabled:cursor-not-allowed has-disabled:text-dim">
        <input
          class={look}
          checked={checked}
          disabled={!!disabledReason}
          aria-describedby={disabledReason && reason}
          onChange={(e) => onChange?.(e.currentTarget.checked)}
          {...input}
        />
        <span>{children}</span>
        {state && (
          <span class="text-muted" aria-hidden="true">
            {state}
          </span>
        )}
      </label>
      {disabledReason && <span id={reason}>{disabledReason}</span>}
    </span>
  )
}

export const Checkbox = (props: ToggleProps) => <Toggle look={checkbox} input={{ type: 'checkbox' }} {...props} />
export const Radio = ({ name, ...props }: ToggleProps & { name: string }) => (
  <Toggle look={radio} input={{ type: 'radio', name }} {...props} />
)
export const Switch = (props: ToggleProps) => (
  <Toggle
    look={switchLook}
    input={{ type: 'checkbox', role: 'switch' }}
    state={props.checked ? 'On' : 'Off'}
    {...props}
  />
)

/** A choice between a few options that are all visible. */
export function Segmented({
  label,
  value,
  options,
  onChange,
}: {
  label: string
  value: string
  options: Option[]
  onChange?: (value: string) => void
}) {
  const name = useId()
  return (
    <fieldset class="min-w-0">
      <legend class="type-overline mb-2 text-muted">{label}</legend>
      <div class="inline-flex flex-wrap rounded-control border border-field">
        {options.map((o) => (
          <label
            key={o.value}
            class="relative flex min-h-touch cursor-pointer items-center px-4 hover:bg-raised has-checked:bg-action has-checked:font-semibold has-checked:text-on-action has-focus-visible:z-1 has-focus-visible:focus-ring"
          >
            <input
              class="absolute inset-0 cursor-[inherit] opacity-0"
              type="radio"
              name={name}
              checked={o.value === value}
              onChange={() => onChange?.(o.value)}
            />
            {o.label}
          </label>
        ))}
      </div>
    </fieldset>
  )
}

/** Nothing is selected until the user chooses. facts are [name, value] pairs. */
export function StorageClassChoice({
  id,
  value,
  facts,
  disabledReasons = {},
  onChange,
  error,
}: {
  /** Set it when an ErrorSummary has to link here. */
  id?: string
  value?: StorageClass
  facts: Record<StorageClass, [string, string][]>
  disabledReasons?: Partial<Record<StorageClass, string>>
  onChange?: (value: StorageClass) => void
  error?: string
}) {
  const name = useId()
  return (
    <fieldset
      id={id}
      tabIndex={-1}
      aria-describedby={error && `${name}-error`}
      class="grid grid-cols-[repeat(auto-fit,minmax(min(250px,100%),1fr))] gap-4"
    >
      <legend class="sr-only">Storage class</legend>
      {(Object.keys(storageClasses) as StorageClass[]).map((c) => (
        <div
          key={c}
          class="relative rounded-control border border-field bg-surface p-4 hover:border-muted has-checked:border-text has-checked:bg-raised has-checked:outline has-checked:outline-text has-focus-visible:focus-ring has-disabled:border-line has-disabled:bg-ground"
        >
          {/* Covers the whole card, so that a click anywhere chooses it. */}
          <label class="type-title flex min-h-touch cursor-pointer items-center justify-between gap-2.5 after:absolute after:inset-0 has-disabled:cursor-not-allowed has-disabled:text-dim">
            <StorageClassName of={c} size={24} />
            <input
              class={`${radio} outline-none`}
              type="radio"
              name={name}
              checked={c === value}
              disabled={!!disabledReasons[c]}
              aria-describedby={`${name}-${c}`}
              onChange={() => onChange?.(c)}
            />
          </label>
          <div id={`${name}-${c}`}>
            {disabledReasons[c] && <p class="border-t border-line py-2 text-muted">{disabledReasons[c]}</p>}
            <dl>
              {facts[c].map(([fact, text]) => (
                <div key={fact} class="grid grid-cols-[110px_minmax(0,1fr)] gap-3 border-t border-line py-2">
                  <dt class="text-muted">{fact}</dt>
                  <dd class={disabledReasons[c] && 'text-muted'}>{text}</dd>
                </div>
              ))}
            </dl>
          </div>
        </div>
      ))}
      {error && (
        <div class="col-span-full">
          <FieldError id={`${name}-error`}>{error}</FieldError>
        </div>
      )}
    </fieldset>
  )
}

export function FolderPicker({
  label,
  id: ownId,
  folders,
  chosen,
  onChange,
  error,
  plain,
}: {
  label: string
  /** Set it when an ErrorSummary has to link here. */
  id?: string
  /** For other things than folders, whose names then stand in for a path. */
  plain?: boolean
  folders: { path: string; size?: string; note?: string; disabledReason?: string }[]
  chosen: string[]
  onChange?: (chosen: string[]) => void
  error?: string
}) {
  const generatedId = useId()
  const id = ownId ?? generatedId
  const picker = (
    <fieldset
      id={id}
      tabIndex={-1}
      aria-describedby={error && `${id}-error`}
      class={`rounded-control border bg-surface ${error ? 'border-danger' : 'border-line'}`}
    >
      <legend class="sr-only">{label}</legend>
      {folders.map(({ path, size, note, disabledReason }, n) => (
        <label
          key={path}
          class="flex min-h-touch cursor-pointer flex-wrap items-center gap-x-3 border-line px-3 not-first-of-type:border-t hover:bg-raised has-disabled:cursor-not-allowed has-disabled:text-dim"
        >
          <input
            class={checkbox}
            type="checkbox"
            checked={chosen.includes(path)}
            disabled={!!disabledReason}
            aria-label={path}
            aria-describedby={(disabledReason || note) && `${id}-${n}`}
            onChange={(e) => onChange?.(e.currentTarget.checked ? [...chosen, path] : chosen.filter((p) => p !== path))}
          />
          {!plain && <Icon name="folder" size={18} class="text-action" />}
          <span class={`min-w-0 flex-1 wrap-anywhere ${plain ? 'type-data' : ''}`}>{path}</span>
          {(disabledReason || note) && (
            <span id={`${id}-${n}`} class="type-caption max-desktop:basis-full max-desktop:pb-2 max-desktop:pl-8">
              {disabledReason || note}
            </span>
          )}
          {size && <span class="type-data text-muted">{size}</span>}
        </label>
      ))}
    </fieldset>
  )
  return (
    <div>
      {picker}
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
    </div>
  )
}
