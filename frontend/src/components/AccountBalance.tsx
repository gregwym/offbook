import { AmountDisplay } from './AmountDisplay'
import { isLiabilityType, type Account } from '../types/account'
import { subDecimal } from '../lib/decimal'

export function LedgerBalance({ account }: { account: Account }) {
  const card = account.card_balance
  const amount = (balance: string) => <AccountBalance accountType={account.account_type} balance={balance} currency={account.currency} />
  if (!card) return amount(account.balance)
  return (
    <span className="inline-flex flex-col gap-0.5">
      <span>{card.posted === null ? 'Balance unknown' : <>Posted {amount(card.posted)}</>}</span>
      {account.last_observed_balance == null && <span className="text-xs font-normal">Bank balance unavailable</span>}
      {card.pending !== '0' && <span className="text-xs font-normal">Pending {amount(card.pending)}</span>}
      {card.posted !== null && card.pending !== '0' && <span className="text-xs font-normal">Including pending {amount(account.balance)}</span>}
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
        <span className="text-xs font-normal text-gray-500">credit</span>
      </span>
    )
  }
  return formatted
}
