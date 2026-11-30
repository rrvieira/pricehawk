import type { Money, Problems } from '../api'
import { formatInterval, formatMoney, INTERVALS, parseAmount } from '../format'
import type { WatchDraft } from '../watch'
import { Checkbox, SelectField, TextField } from './fields'

interface Props {
  draft: WatchDraft
  onChange: (draft: WatchDraft) => void
  problems: Problems
  /** The price now, to compare the target to. */
  price: Money | null
  /** Whether to offer Amazon's other stores. */
  amazon: boolean
  /** How often products are checked by default. */
  defaultInterval: number
}

/** What to be told about a product, and how often to check it. */
export function WatchFields({ draft, onChange, problems, price, amazon, defaultInterval }: Props) {
  const set = (change: Partial<WatchDraft>) => onChange({ ...draft, ...change })
  const target = parseAmount(draft.target)
  const already = price && target !== null && target > 0 && price.cents <= target

  return (
    <div className="watch-fields">
      <fieldset className={`field${problems.watch ? ' invalid' : ''}`}>
        <legend>Tell me when</legend>
        <Checkbox label="It's back in stock" checked={draft.stock} onChange={(stock) => set({ stock })} />
        <Checkbox label="Its price drops" checked={draft.price} onChange={(p) => set({ price: p })} />
        {problems.watch && <p className="field-note problem">{problems.watch}</p>}
      </fieldset>
      {draft.price && (
        <TextField
          label="Target price"
          inputMode="decimal"
          placeholder="Any drop"
          className="short"
          value={draft.target}
          problem={problems['watch.target']}
          hint={
            already
              ? `It costs ${formatMoney(price)} already: you're told when it drops below that.`
              : 'Told when it drops to this price or below. Empty: any drop.'
          }
          onChange={(value) => set({ target: value })}
        />
      )}
      {amazon && (
        <Checkbox
          label="Count Amazon's other stores"
          hint="Such as Amazon UK selling on amazon.es. They ship from elsewhere: delivery and returns may differ."
          checked={draft.otherSellers}
          onChange={(otherSellers) => set({ otherSellers })}
        />
      )}
      <SelectField
        label="Check"
        className="short"
        value={draft.intervalMinutes}
        options={[
          { value: 0, label: `Every ${formatInterval(defaultInterval)} (default)` },
          ...INTERVALS.map((m) => ({ value: m, label: `Every ${formatInterval(m)}` })),
        ]}
        problem={problems.intervalMinutes}
        onChange={(intervalMinutes) => set({ intervalMinutes })}
      />
    </div>
  )
}
