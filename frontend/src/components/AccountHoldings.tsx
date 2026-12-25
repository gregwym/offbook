import { Fragment } from 'react'
import { Link } from 'react-router-dom'
import { HoldingSources } from './HoldingSources'
import { AccountBalance } from './AccountBalance'
import { AmountDisplay } from './AmountDisplay'
import { PartialBadge } from './PartialBadge'
import { PriceDate } from './PriceDate'
import { assetTransactionsHref } from '../lib/accountActions'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import type { Account } from '../types/account'
import { ASSET_KINDS, assetKindLabel } from '../types/asset'

export function AccountHoldings({ account, refreshAccount }: { account: Account; refreshAccount: () => void }) {
  const positions = account.positions ?? []
  const sources = account.holding_sources ?? []
  const withoutPosition = sources.filter((source) => !positions.some((p) => p.asset_id === source.target_id))

  return (
    <section className="card mt-4" aria-labelledby="holdings-title">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-3 sm:px-4">
        <h2 id="holdings-title" className="font-semibold text-ink">Holdings</h2>
        {!account.holdings_pending && (
          <div className="flex items-center gap-1.5 text-sm">
            <AccountBalance accountType={account.account_type} balance={account.balance} currency={account.currency} />
            {!account.balance_complete && (
              <PartialBadge label={account.unpriced_assets?.length ? undefined : 'balances unconfirmed'} />
            )}
          </div>
        )}
      </div>
      {account.holdings_notice && (
        <p className="wrap-anywhere whitespace-pre-line bg-warn-wash px-3 py-2 text-sm text-warn sm:px-4">
          {account.holdings_notice}
        </p>
      )}
      {account.holdings_pending && !account.holdings_notice ? (
        <p className="border-t border-line px-3 py-4 text-sm text-warn sm:px-4">
          Holdings unavailable. <Link to={RECONNECT_PATH} className="underline">Check connection</Link>
        </p>
      ) : positions.length === 0 ? (
        <p className="border-t border-line px-3 py-4 text-sm text-sub sm:px-4">
          {account.balance_complete ? 'No holdings yet.' : 'No confirmed holdings yet.'}
        </p>
      ) : (
        <table aria-labelledby="holdings-title" className="w-full table-fixed border-t border-line text-sm">
          <thead className="table-head">
            <tr>
              <th scope="col" className="w-[37%] px-3 py-2 text-left font-medium sm:px-4">Asset</th>
              <th scope="col" className="w-[32%] px-1 py-2 text-right font-medium sm:w-[29%]">Quantity</th>
              <th scope="col" className="px-3 py-2 text-right font-medium sm:px-4">Value</th>
            </tr>
          </thead>
          {ASSET_KINDS.map((kind) => {
            const group = positions.filter((position) => (position.allocation_kind ?? position.kind) === kind)
            if (group.length === 0) return null
            return (
              <tbody key={kind} aria-label={assetKindLabel(kind)} className="divide-y divide-line">
                <tr className="border-t border-line bg-muted">
                  <th scope="rowgroup" colSpan={3} className="px-3 py-1.5 text-left text-xs font-semibold text-sub sm:px-4">
                    {assetKindLabel(kind)}
                  </th>
                </tr>
                {group.map((position) => (
                  <Fragment key={position.asset_id}>
                    <tr className="align-top">
                      <th scope="row" className="break-words px-3 text-left font-medium text-ink sm:px-4">
                        <Link
                          to={assetTransactionsHref(account.id, position.asset_id)}
                          aria-label={`${position.symbol} ${position.display_name ?? ''} (${assetKindLabel(position.kind)}) transactions`}
                          className="flex min-h-11 flex-col justify-center rounded-sm text-accent underline underline-offset-2 focus-visible:outline-2 focus-visible:outline-accent"
                        >
                          {position.symbol}
                          {position.display_name && position.display_name !== position.symbol && (
                            <span className="block text-xs font-normal text-sub no-underline">{position.display_name}</span>
                          )}
                        </Link>
                        {position.balance_unconfirmed && (
                          <span className="mb-2 block text-xs font-normal text-warn">
                            Unverified · no opening or reported quantity
                          </span>
                        )}
                      </th>
                      <td className="break-all px-1 py-2 text-right text-xs tabular-nums text-body sm:text-sm">{position.quantity}</td>
                      <td className="px-3 py-2 text-right tabular-nums text-ink sm:px-4">
                        {position.value === null
                          ? <span className="text-xs text-warn">
                              {position.balance_unconfirmed ? 'Quantity unverified' : 'No price yet'}
                            </span>
                          : <AmountDisplay amount={position.value} currency={account.currency} className="!whitespace-normal" />}
                        <PriceDate value={position.price_as_of} label="Price from" />
                      </td>
                    </tr>
                    {sources.some((s) => s.target_id === position.asset_id) && (
                      <tr><td colSpan={3}>
                        <HoldingSources account={account} refreshAccount={refreshAccount} label={position.symbol}
                          sources={sources.filter((s) => s.target_id === position.asset_id)} />
                      </td></tr>
                    )}
                  </Fragment>
                ))}
              </tbody>
            )
          })}
        </table>
      )}
      {Array.from(new Set(withoutPosition.map((s) => s.target_id)), (target) => {
        const group = withoutPosition.filter((s) => s.target_id === target)
        const label = target === null ? 'Unconfirmed' : group.map((s) => s.symbol).join(' + ')
        return <HoldingSources key={target ?? 'unconfirmed'} account={account} refreshAccount={refreshAccount} sources={group} label={label} />
      })}
    </section>
  )
}
