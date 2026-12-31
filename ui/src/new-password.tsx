import { useState } from 'preact/hooks'
import { TextField } from './controls'

const minLength = 12 // the service checks this too

/** The fields for choosing a password. missing says what is still to do, or nothing once password can be used. */
export function useNewPassword({ label, repeatLabel, hint }: { label: string; repeatLabel: string; hint: string }) {
  const [password, setPassword] = useState('')
  const [repeated, setRepeated] = useState('')
  // Errors wait until the field is left, so that nobody is corrected while typing.
  const [left, setLeft] = useState({ password: false, repeated: false })
  const length = [...password].length
  const short = length < minLength
  const differs = repeated !== password
  const missing = !password
    ? 'Choose a password to continue.'
    : short || (repeated && differs)
      ? 'Fix the password to continue.'
      : differs
        ? 'Confirm the password to continue.'
        : undefined
  const fields = (
    <>
      <div onFocusOut={() => setLeft({ ...left, password: true })}>
        <TextField
          label={label}
          name="password"
          secret
          autoComplete="new-password"
          value={password}
          onInput={setPassword}
          hint={`At least ${minLength} characters. ${hint}`}
          error={
            left.password && password && short
              ? `This password has ${length} ${length === 1 ? 'character' : 'characters'}. Use at least ${minLength}.`
              : undefined
          }
        />
      </div>
      <div onFocusOut={() => setLeft({ ...left, repeated: true })}>
        <TextField
          label={repeatLabel}
          name="confirm"
          secret
          autoComplete="new-password"
          value={repeated}
          onInput={setRepeated}
          error={
            left.repeated && repeated && differs ? 'The two passwords differ. Type the same password again.' : undefined
          }
        />
      </div>
    </>
  )
  return { password, missing, fields }
}
