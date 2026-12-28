import { Link } from 'react-router-dom'
import { RECONNECT_PATH } from '../../lib/plaidReconnect'
import { syncQuiet } from '../../lib/syncReminder'
import type { Account } from '../../types/account'
import { LedgerBalance } from '../AccountBalance'
import { PartialBadge } from '../PartialBadge'

// AccountFigure is the account's balance, or why there is none yet, with the
// holdings it is missing.
export function AccountFigure({ account: a }: { account: Account }) {
  if (a.holdings_pending) {
    return (
      <div className={`text-[0.8125rem] font-normal ${syncQuiet(a) ? 'text-sub' : 'text-warn'}`}>
        {a.holdings_notice ? 'No confirmed holdings yet.' : <>Holdings unavailable. <Link to={RECONNECT_PATH} className="relative z-1 underline">Check connection</Link></>}
      </div>
    )
  }
  return (
    <>
      <LedgerBalance account={a} />
      {!a.balance_complete && <PartialBadge label={a.unpriced_assets?.length ? undefined : 'balances unconfirmed'} />}
      {!a.balance_complete && a.unpriced_assets?.map((u) => (
        <div key={u.asset_id} className="mt-0.5 text-xs font-normal tracking-normal text-warn">No price yet: <span className="font-medium">{u.symbol}</span></div>
      ))}
    </>
  )
}
