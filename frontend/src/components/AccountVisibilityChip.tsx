import { useEffect, useState } from 'react'
import { ChevronDown, Eye, EyeOff, Lock } from 'lucide-react'
import {
  listAccountShares,
  setAccountShare,
  type AccountShareVisibility,
} from '../api/accountShares'
import { Menu } from './Menu'

type Props = {
  accountID: number
  householdID: number
}

const OPTIONS: Array<{ value: AccountShareVisibility; label: string; description: string; icon: React.ComponentType<{ size?: number }> }> = [
  {
    value: 'private',
    label: 'Private',
    description: 'Hidden from the household. Default for new accounts.',
    icon: Lock,
  },
  {
    value: 'balance_only',
    label: 'Balance-only',
    description: "Household sees this account's balance in aggregates. Transactions stay private.",
    icon: EyeOff,
  },
  {
    value: 'balance_and_txns',
    label: 'Balance + transactions',
    description: 'Household sees the balance and every transaction in shared aggregates.',
    icon: Eye,
  },
]

const STYLES: Record<AccountShareVisibility, string> = {
  private: '',
  balance_only: 'badge-accent',
  balance_and_txns: 'badge-gain',
}

// AccountVisibilityChip shows what the household sees of an account
// and lets its owner change it.
// Read happens lazily on mount; PUT is optimistic with rollback on error.
export function AccountVisibilityChip({ accountID, householdID }: Props) {
  const [visibility, setVisibility] = useState<AccountShareVisibility>('private')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    // A user is in one household at most, so an account has one share or none.
    listAccountShares(accountID)
      .then((shares) => setVisibility(shares[0]?.visibility ?? 'private'))
      .catch(() => {
        // Ignore — the chip falls back to 'private' (the absent-row default).
      })
      .finally(() => setLoading(false))
  }, [accountID])

  const choose = async (next: AccountShareVisibility) => {
    if (next === visibility) return
    const prev = visibility
    setVisibility(next)
    setSaving(true)
    try {
      await setAccountShare(accountID, householdID, next)
    } catch {
      setVisibility(prev)
    } finally {
      setSaving(false)
    }
  }

  const current = OPTIONS.find((o) => o.value === visibility) ?? OPTIONS[0]
  const Icon = current.icon

  if (loading || saving) return <span className="badge opacity-60"><Icon size={12} /> {loading ? '…' : current.label}</span>
  return (
    <Menu
      label="Household visibility"
      triggerLabel={`Household visibility: ${current.label}`}
      title={current.description}
      triggerClassName={`badge ${STYLES[visibility]}`}
      trigger={<><Icon size={12} /> {current.label} <ChevronDown size={12} className="opacity-70" /></>}
      items={OPTIONS.map(({ value, label, description, icon: Option }) => ({
        key: value,
        checked: value === visibility,
        ariaLabel: label,
        label: (
          <span className="flex max-w-64 items-start gap-2.5 py-1.5">
            <span className="mt-0.5"><Option size={15} /></span>
            <span><span className="block font-medium text-ink">{label}</span><span className="block text-xs text-sub">{description}</span></span>
          </span>
        ),
        onSelect: () => void choose(value),
      }))}
    />
  )
}
