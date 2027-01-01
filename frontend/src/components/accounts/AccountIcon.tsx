import { Banknote, Bitcoin, ChartLine, CreditCard, HandCoins, House, Landmark, PiggyBank, Wallet, type LucideIcon } from 'lucide-react'
import type { AccountType } from '../../types/account'

const ICONS: Record<AccountType, LucideIcon> = {
  checking: Landmark,
  savings: PiggyBank,
  credit_card: CreditCard,
  loan: HandCoins,
  investment: ChartLine,
  crypto: Bitcoin,
  cash: Banknote,
  other: Wallet,
  fixed_asset: House,
}

// Each kind has its own color; the rest use the accent.
const COLORS: Partial<Record<AccountType, string>> = {
  checking: 'var(--color-series-4)',
  savings: 'var(--color-series-2)',
  cash: 'var(--color-series-2)',
  credit_card: 'var(--color-series-5)',
  loan: 'var(--color-series-5)',
  crypto: 'var(--color-series-3)',
}

export function AccountIcon({ type }: { type: AccountType }) {
  const Icon = ICONS[type] ?? Wallet
  const color = COLORS[type] ?? 'var(--color-accent)'
  return (
    <span
      aria-hidden="true"
      className="grid size-9 shrink-0 place-items-center rounded-md"
      style={{ background: `color-mix(in srgb, ${color} 14%, transparent)`, color: `color-mix(in srgb, ${color} 68%, var(--color-ink))` }}
    >
      <Icon size={17} />
    </span>
  )
}
