import type { Account } from '../../types/account'
import { inputClass } from '../fieldStyles'

// FixedAssetSelect picks which added fixed asset a payment bought. "Not added
// here" is the default and saves without choosing an asset (#1243).
export function FixedAssetSelect({ value, accounts, label, onChange, disabled, className = '' }: {
  value: number | null
  accounts: Account[]
  label: string
  onChange: (id: number | null) => void
  disabled?: boolean
  className?: string
}) {
  const known = value != null && accounts.some((account) => account.id === value)
  return (
    <select
      aria-label={label}
      className={`${inputClass} ${className}`}
      value={value != null ? String(value) : ''}
      disabled={disabled}
      onChange={(event) => onChange(event.target.value === '' ? null : Number(event.target.value))}
    >
      <option value="">Not added here</option>
      {accounts.map((account) => <option key={account.id} value={String(account.id)}>{account.name}</option>)}
      {value != null && !known && <option value={String(value)}>Asset #{value}</option>}
    </select>
  )
}
