import { AmountDisplay } from './AmountDisplay'
import { isLiabilityType, type Account } from '../types/account'
import { subDecimal } from '../lib/decimal'

// LedgerBalance is an account's balance. A card shows what has posted, as its
// bank does, and says so while something is still pending.
export function LedgerBalance({ account }: { account: Account }) {
  const card = account.card_balance
  const amount = (balance: string) => <AccountBalance accountType={account.account_type} balance={balance} currency={account.currency} />
  if (!card) return amount(account.balance)
  const pending = card.pending !== '0'
  const line = 'block text-xs font-normal tracking-normal text-sub'
  return (
    <span className="inline-block">
      {card.posted === null ? 'Balance unknown' : amount(card.posted)}
      {card.posted !== null && pending && <span className={line}>Posted</span>}
      {account.last_observed_balance == null && <span className={line}>Bank balance unavailable</span>}
      {pending && <span className={line}>Pending {amount(card.pending)}</span>}
      {card.posted !== null && pending && <span className={line}>Including pending {amount(account.balance)}</span>}
    </span>
  )
}

export function AccountBalance({ accountType, liability, balance, currency }: {
  // Either the account's type, or liability=true for a liabilities-only
  // subtotal (Credit cards / Loans groups).
  accountType?: string
  liability?: boolean
  balance: string
  currency: string
}) {
  const isLiability = liability ?? isLiabilityType(accountType ?? '')
  const amount = isLiability ? subDecimal(balance, '0') : balance
  const formatted = <AmountDisplay amount={amount} currency={currency} />
  if (isLiability && amount !== '0' && !amount.startsWith('-')) {
    return (
      <span title="In credit: the lender owes you">
        {formatted}{' '}
        <span className="text-xs font-normal text-sub">credit</span>
      </span>
    )
  }
  return formatted
}
