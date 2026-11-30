import { useId, type ReactNode } from 'react'

interface FieldProps {
  label: string
  value: string
  onChange: (value: string) => void
  problem?: string
  hint?: ReactNode
}

interface TextFieldProps extends FieldProps {
  type?: 'text' | 'password' | 'url'
  inputMode?: 'numeric' | 'decimal' | 'url'
  placeholder?: string
  autoComplete?: string
  className?: string
  autoFocus?: boolean
  /** Shown below the field, problem or not. */
  action?: ReactNode
}

export function TextField(props: TextFieldProps) {
  const { label, value, onChange, problem, hint, type = 'text', className, action, ...input } = props
  const id = useId()
  return (
    <div className={`field${problem ? ' invalid' : ''}${className ? ` ${className}` : ''}`}>
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        type={type}
        value={value}
        onChange={(ev) => onChange(ev.target.value)}
        spellCheck={false}
        autoCapitalize="off"
        aria-invalid={problem ? true : undefined}
        aria-describedby={problem || hint ? `${id}-note` : undefined}
        {...input}
      />
      <FieldNote id={`${id}-note`} problem={problem} hint={hint} />
      {action && <p className="field-note">{action}</p>}
    </div>
  )
}

/** A credential, which the server never sends back: left empty, the saved one
 *  is kept. */
export function SecretField({ saved, hint, ...props }: FieldProps & { saved: boolean }) {
  return (
    <TextField
      type="password"
      // Keeps browsers from filling in a password of theirs.
      autoComplete="new-password"
      placeholder={saved ? '••••••••' : undefined}
      hint={hint ?? (saved ? 'Saved. Leave it empty to keep it.' : undefined)}
      {...props}
    />
  )
}

interface SelectFieldProps<T extends string | number> {
  label: string
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
  problem?: string
  hint?: ReactNode
  className?: string
}

export function SelectField<T extends string | number>(props: SelectFieldProps<T>) {
  const { label, value, options, onChange, problem, hint, className } = props
  const id = useId()
  return (
    <div className={`field${problem ? ' invalid' : ''}${className ? ` ${className}` : ''}`}>
      <label htmlFor={id}>{label}</label>
      <select
        id={id}
        value={String(value)}
        onChange={(ev) => {
          const option = options.find((o) => String(o.value) === ev.target.value)
          if (option) onChange(option.value)
        }}
        aria-invalid={problem ? true : undefined}
        aria-describedby={problem || hint ? `${id}-note` : undefined}
      >
        {options.map((o) => (
          <option key={String(o.value)} value={String(o.value)}>
            {o.label}
          </option>
        ))}
      </select>
      <FieldNote id={`${id}-note`} problem={problem} hint={hint} />
    </div>
  )
}

interface CheckboxProps {
  label: ReactNode
  checked: boolean
  onChange: (checked: boolean) => void
  hint?: ReactNode
  disabled?: boolean
}

export function Checkbox({ label, checked, onChange, hint, disabled }: CheckboxProps) {
  const id = useId()
  return (
    <div className="checkbox">
      <input
        id={id}
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(ev) => onChange(ev.target.checked)}
        aria-describedby={hint ? `${id}-note` : undefined}
      />
      <div>
        <label htmlFor={id}>{label}</label>
        {hint && (
          <p id={`${id}-note`} className="field-note">
            {hint}
          </p>
        )}
      </div>
    </div>
  )
}

export function FieldNote({ id, problem, hint }: { id: string; problem?: string; hint?: ReactNode }) {
  if (problem) {
    return (
      <p id={id} className="field-note problem">
        {problem}
      </p>
    )
  }
  return hint ? (
    <p id={id} className="field-note">
      {hint}
    </p>
  ) : null
}
