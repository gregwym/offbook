import { TriangleAlert } from 'lucide-react'
import { accountReconciliationHref } from '../lib/accountActions'
import type { Account } from '../types/account'
import { AmountDisplay } from './AmountDisplay'
import { DetailLink } from './DetailLink'

// AttentionLink says why an account needs a look and opens the place to settle
// it (#697). The reason is visible text, since touch screens show no tooltip.
export function AttentionLink({ account: a }: { account: Account }) {
  return (
    <DetailLink to={accountReconciliationHref(a.id)} className="badge badge-warn min-h-8 hover:underline pointer-coarse:min-h-10">
      <TriangleAlert size={13} aria-hidden="true" className="shrink-0" />
      {a.attention_count === 1 && a.attention_amount
        ? <span>Difference of <AmountDisplay amount={a.attention_amount} currency={a.currency} /></span>
        : a.attention_count && a.attention_count > 1 ? `${a.attention_count} balances differ` : 'Review the reported balance'}
    </DetailLink>
  )
}
