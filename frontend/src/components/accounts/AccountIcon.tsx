import { Banknote, Bitcoin, ChartLine, CreditCard, HandCoins, Landmark, PiggyBank, Wallet, type LucideIcon } from 'lucide-react'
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
}

export function AccountIcon({ type }: { type: AccountType }) {
  const Icon = ICONS[type] ?? Wallet
  return <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-md bg-tint text-accent"><Icon size={17} /></span>
}
