import type { ComponentChildren } from 'preact'
import { useId, useState } from 'preact/hooks'
import css from './controls.module.css'
import { Icon, type IconName } from './icons'
import { StorageClassName, storageClasses, type StorageClass } from './status'

type ButtonProps = {
  children: ComponentChildren
  /** dangerFinal is the last step of a destructive action, inside its dialog. */
  kind?: 'primary' | 'secondary' | 'danger' | 'dangerFinal' | 'link'
  icon?: IconName
  type?: 'button' | 'submit'
  /** Makes it a link that looks like a button. */
  href?: string
  onClick?: () => void
  autoFocus?: boolean
  busy?: boolean
  /** The only way to disable a button, so the reason is always shown beside it. */
  disabledReason?: string
}

export function Button({ children, kind = 'secondary', icon, type = 'button', href, onClick, autoFocus, busy, disabledReason }: ButtonProps) {
  const reason = useId()
  const content = <>{(busy || icon) && <Icon name={busy ? 'refresh' : icon!} />}{children}</>
  const look = `${css.button} ${css[kind]}`
  if (href && !disabledReason) return <a class={look} href={href} onClick={onClick}>{content}</a>
  const button = (
    <button class={look} type={type} autoFocus={autoFocus} disabled={!!disabledReason} aria-describedby={disabledReason && reason}
      aria-busy={busy} aria-disabled={busy}
      onClick={busy ? (e) => e.preventDefault() : onClick}>
      {content}
    </button>
  )
  if (!disabledReason) return button
  return <span class={css.withReason}>{button}<span id={reason}>{disabledReason}</span></span>
}

/** A row of buttons. */
export function Actions({ children }: { children: ComponentChildren }) {
  return <div class={css.actions}>{children}</div>
}

type FieldProps = {
  label: string
  /** Set it when an ErrorSummary has to link here. */
  id?: string
  hint?: string
  error?: string
  /** Replaces the hint and disables the field. */
  disabledReason?: string
}

function Field({ label, id: ownId, hint, error, disabledReason, children }: FieldProps & {
  children: (control: { id: string; disabled: boolean; 'aria-describedby'?: string; 'aria-invalid'?: boolean }) => ComponentChildren
}) {
  const generatedId = useId()
  const id = ownId ?? generatedId
  const help = disabledReason ?? hint
  const describedBy = [error && `${id}-error`, help && `${id}-help`].filter(Boolean).join(' ') || undefined
  return (
    <div class={css.field}>
      <label for={id}>{label}</label>
      {children({ id, disabled: !!disabledReason, 'aria-describedby': describedBy, 'aria-invalid': error ? true : undefined })}
      {error && <p id={`${id}-error`} class={css.error}><Icon name="cross" /><span>{error}</span></p>}
      {help && <p id={`${id}-help`} class={css.help}>{help}</p>}
    </div>
  )
}

type TextFieldProps = FieldProps & {
  value: string
  onInput?: (value: string) => void
  placeholder?: string
  unit?: string
  /** Hides what is typed, with a button to show it. */
  secret?: boolean
  multiline?: boolean
  name?: string
  autoComplete?: 'username' | 'current-password' | 'new-password' | 'off'
}

export function TextField({ value, onInput, placeholder, unit, secret, multiline, name, autoComplete, ...field }: TextFieldProps) {
  const [shown, setShown] = useState(false)
  return (
    <Field {...field}>
      {(control) => multiline
        ? <textarea class={`${css.box} ${css.multiline}`} rows={3} name={name} value={value} placeholder={placeholder}
            onInput={(e) => onInput?.(e.currentTarget.value)} {...control} />
        : <div class={css.box}>
            <input type={(secret && !shown ? 'password' : 'text') as 'text'} name={name} value={value} placeholder={placeholder} autoComplete={autoComplete}
              spellcheck={!secret} onInput={(e) => onInput?.(e.currentTarget.value)} {...control} />
            {unit && <span class={css.unit}>{unit}</span>}
            {secret && (
              <button class={css.show} type="button" aria-controls={control.id} aria-label={`${shown ? 'Hide' : 'Show'} ${field.label}`}
                onClick={() => setShown(!shown)}><Icon name="eye" />{shown ? 'Hide' : 'Show'}</button>
            )}
          </div>}
    </Field>
  )
}

type Option = { value: string; label: string }

export function Select({ value, options, onChange, ...field }: FieldProps & { value: string; options: Option[]; onChange?: (value: string) => void }) {
  return (
    <Field {...field}>
      {(control) => (
        <div class={css.selectBox}>
          <select class={css.box} value={value} onChange={(e) => onChange?.(e.currentTarget.value)} {...control}>
            {options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
          </select>
          <Icon name="chevron" />
        </div>
      )}
    </Field>
  )
}

type ToggleProps = { children: ComponentChildren; checked: boolean; onChange?: (checked: boolean) => void; disabledReason?: string }

function Toggle({ children, checked, onChange, disabledReason, look, state, input }: ToggleProps & {
  look: string; state?: string; input: { type: 'checkbox'; role?: 'switch' } | { type: 'radio'; name: string }
}) {
  const reason = useId()
  return (
    <span class={css.withReason}>
      <label class={css.toggle}>
        <input class={look} checked={checked} disabled={!!disabledReason} aria-describedby={disabledReason && reason}
          onChange={(e) => onChange?.(e.currentTarget.checked)} {...input} />
        <span>{children}</span>
        {state && <span class={css.state} aria-hidden="true">{state}</span>}
      </label>
      {disabledReason && <span id={reason}>{disabledReason}</span>}
    </span>
  )
}

export const Checkbox = (props: ToggleProps) => <Toggle look={css.checkbox} input={{ type: 'checkbox' }} {...props} />
export const Radio = ({ name, ...props }: ToggleProps & { name: string }) => <Toggle look={css.radio} input={{ type: 'radio', name }} {...props} />
export const Switch = (props: ToggleProps) =>
  <Toggle look={css.switch} input={{ type: 'checkbox', role: 'switch' }} state={props.checked ? 'On' : 'Off'} {...props} />

/** A choice between a few options that are all visible. */
export function Segmented({ label, value, options, onChange }: { label: string; value: string; options: Option[]; onChange?: (value: string) => void }) {
  const name = useId()
  return (
    <fieldset class={css.segmentedField}>
      <legend>{label}</legend>
      <div class={css.segmented}>
        {options.map((o) => (
          <label key={o.value}>
            <input type="radio" name={name} checked={o.value === value} onChange={() => onChange?.(o.value)} />{o.label}
          </label>
        ))}
      </div>
    </fieldset>
  )
}

/** Nothing is selected until the user chooses. facts are [name, value] pairs. */
export function StorageClassChoice({ value, facts, onChange }: {
  value?: StorageClass
  facts: Record<StorageClass, [string, string][]>
  onChange?: (value: StorageClass) => void
}) {
  const name = useId()
  return (
    <fieldset class={css.classes}>
      <legend class="visually-hidden">Storage class</legend>
      {(Object.keys(storageClasses) as StorageClass[]).map((c) => (
        <div key={c} class={css.classCard}>
          <label>
            <StorageClassName of={c} size={24} />
            <input class={css.radio} type="radio" name={name} checked={c === value} aria-describedby={`${name}-${c}`} onChange={() => onChange?.(c)} />
          </label>
          <dl id={`${name}-${c}`}>{facts[c].map(([fact, text]) => <div key={fact}><dt>{fact}</dt><dd>{text}</dd></div>)}</dl>
        </div>
      ))}
    </fieldset>
  )
}

export function FolderPicker({ label, folders, chosen, onChange }: {
  label: string
  folders: { path: string; size?: string }[]
  chosen: string[]
  onChange?: (chosen: string[]) => void
}) {
  return (
    <fieldset class={css.folders}>
      <legend class="visually-hidden">{label}</legend>
      {folders.map(({ path, size }) => (
        <label key={path}>
          <input class={css.checkbox} type="checkbox" checked={chosen.includes(path)}
            onChange={(e) => onChange?.(e.currentTarget.checked ? [...chosen, path] : chosen.filter((p) => p !== path))} />
          <Icon name="folder" size={18} />
          <span class={css.path}>{path}</span>
          {size && <span class={css.size}>{size}</span>}
        </label>
      ))}
    </fieldset>
  )
}
