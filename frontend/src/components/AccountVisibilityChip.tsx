import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, Eye, EyeOff, Lock, RefreshCw } from 'lucide-react'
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
  const [state, setState] = useState<'loading' | 'ready' | 'saving' | 'unread' | 'unsaved'>('loading')

  const load = useCallback(() => listAccountShares(accountID)
    .then((shares) => {
      // A user is in one household at most, so an account has one share or none.
      setVisibility(shares[0]?.visibility ?? 'private')
      setState('ready')
    })
    .catch(() => setState('unread')), [accountID])
  useEffect(() => { void load() }, [load])

  const choose = async (next: AccountShareVisibility) => {
    if (next === visibility) return
    const prev = visibility
    setVisibility(next)
    setState('saving')
    try {
      await setAccountShare(accountID, householdID, next)
      setState('ready')
    } catch {
      setVisibility(prev)
      setState('unsaved')
    }
  }

  const current = OPTIONS.find((o) => o.value === visibility) ?? OPTIONS[0]
  const Icon = current.icon

  if (state === 'loading' || state === 'saving') {
    return <span className="badge opacity-60"><Icon size={12} /> {state === 'loading' ? '…' : current.label}</span>
  }
  // What the household sees is never guessed.
  if (state === 'unread') {
    return (
      <button type="button" className="badge badge-warn" onClick={() => { setState('loading'); void load() }}>
        <RefreshCw size={12} /> Couldn’t check sharing
      </button>
    )
  }
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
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
      {state === 'unsaved' && <span role="alert" className="text-xs text-loss">Not saved. Try again.</span>}
    </span>
  )
}
