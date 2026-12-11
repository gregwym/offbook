import { useEffect, useState } from 'react'
import { Link, Navigate, useParams } from 'react-router-dom'
import { ArrowLeft } from 'lucide-react'
import { getAccount } from '../api/accounts'
import { AccountBalance } from '../components/AccountBalance'
import { AmountDisplay } from '../components/AmountDisplay'
import { PartialBadge } from '../components/PartialBadge'
import { accountTransactionsHref, isBrokerage } from '../lib/accountActions'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import type { Account } from '../types/account'
import { ASSET_KINDS, assetKindLabel } from '../types/asset'

type AccountLoad =
  | { status: 'loading' }
  | { status: 'error' }
  | { status: 'ready'; account: Account }

export function AccountHoldingsPage() {
  const { id } = useParams()
  const accountId = Number(id)
  return (
    <div>
      <Link to="/accounts" className="inline-flex min-h-10 items-center gap-1 text-sm text-gray-600 hover:text-indigo-700">
        <ArrowLeft size={14} /> Back to Accounts
      </Link>
      {Number.isSafeInteger(accountId) && accountId > 0
        ? <AccountHoldings key={accountId} accountId={accountId} />
        : <p className="mt-4 text-sm text-red-700">Invalid account.</p>}
    </div>
  )
}

function AccountHoldings({ accountId }: { accountId: number }) {
  const [load, setLoad] = useState<AccountLoad>({ status: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let active = true
    getAccount(accountId)
      .then((account) => { if (active) setLoad({ status: 'ready', account }) })
      .catch(() => { if (active) setLoad({ status: 'error' }) })
    return () => { active = false }
  }, [accountId, attempt])

  if (load.status === 'loading') return <p role="status" className="mt-4 text-sm text-gray-500">Loading…</p>
  if (load.status === 'error') {
    return (
      <div role="alert" className="mt-4 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
        Could not load this account.{' '}
        <button type="button" className="min-h-10 font-medium underline" onClick={() => {
          setLoad({ status: 'loading' })
          setAttempt((previous) => previous + 1)
        }}>Try again</button>
      </div>
    )
  }

  const { account } = load
  if (!isBrokerage(account)) return <Navigate to={accountTransactionsHref(account.id)} replace />
  const positions = account.positions ?? []

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
        <h1 className="wrap-anywhere text-2xl font-semibold text-gray-900">{account.name}</h1>
        <Link to={accountTransactionsHref(account.id)} className="inline-flex min-h-10 items-center text-sm font-medium text-indigo-700 underline">
          View transactions
        </Link>
      </div>
      <section className="mt-4 rounded-lg border border-gray-200 bg-white" aria-labelledby="holdings-title">
        <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-3 sm:px-4">
          <h2 id="holdings-title" className="font-semibold text-gray-900">Holdings</h2>
          {!account.holdings_pending && (
            <div className="flex items-center gap-1.5 text-sm">
              <AccountBalance accountType={account.account_type} balance={account.balance} currency={account.currency} />
              {!account.balance_complete && (
                <PartialBadge label={account.unpriced_assets?.length ? undefined : 'balances unconfirmed'} />
              )}
            </div>
          )}
        </div>
        {account.holdings_pending ? (
          <p className="border-t border-gray-100 px-3 py-4 text-sm text-amber-700 sm:px-4">
            Holdings unavailable. <Link to={RECONNECT_PATH} className="underline">Check connection</Link>
          </p>
        ) : positions.length === 0 ? (
          <p className="border-t border-gray-100 px-3 py-4 text-sm text-gray-500 sm:px-4">
            {account.balance_complete ? 'No holdings yet.' : 'No confirmed holdings yet.'}
          </p>
        ) : (
          <table aria-labelledby="holdings-title" className="w-full table-fixed border-t border-gray-100 text-sm">
            <thead className="text-xs text-gray-500">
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
                <tbody key={kind} aria-label={assetKindLabel(kind)} className="divide-y divide-gray-100">
                  <tr className="border-t border-gray-100 bg-gray-50">
                    <th scope="rowgroup" colSpan={3} className="px-3 py-1.5 text-left text-xs font-semibold text-gray-600 sm:px-4">
                      {assetKindLabel(kind)}
                    </th>
                  </tr>
                  {group.map((position) => (
                    <tr key={position.asset_id} className="align-top">
                      <th scope="row" className="break-words px-3 py-2 text-left font-medium text-gray-900 sm:px-4">
                        {position.symbol}
                        {position.display_name && position.display_name !== position.symbol && (
                          <span className="block text-xs font-normal text-gray-500">{position.display_name}</span>
                        )}
                      </th>
                      <td className="break-all px-1 py-2 text-right text-xs tabular-nums text-gray-700 sm:text-sm">{position.quantity}</td>
                      <td className="px-3 py-2 text-right tabular-nums text-gray-900 sm:px-4">
                        {position.value === null
                          ? <span className="text-xs text-amber-700">Needs a price</span>
                          : <AmountDisplay amount={position.value} currency={account.currency} className="!whitespace-normal" />}
                      </td>
                    </tr>
                  ))}
                </tbody>
              )
            })}
          </table>
        )}
      </section>
    </>
  )
}
