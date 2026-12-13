import { useEffect, useRef, useState } from 'react'
import { ArrowLeft } from 'lucide-react'
import { Link, NavLink, Navigate, useParams } from 'react-router-dom'
import { getAccount } from '../api/accounts'
import { TimeAgo } from '../components/TimeAgo'
import { AccountBalance, LedgerBalance } from '../components/AccountBalance'
import { PartialBadge } from '../components/PartialBadge'
import { accountHoldingsHref, accountTransactionsHref, isBrokerage } from '../lib/accountActions'
import { useAssetsStore } from '../store/assetsStore'
import type { Account } from '../types/account'
import { assetKindLabel } from '../types/asset'
import { AccountHoldings } from '../components/AccountHoldings'
import { ReconciliationPage } from './ReconciliationPage'
import { TransactionsPage } from './TransactionsPage'

type View = { kind: 'transactions' | 'holdings' | 'reconciliation' } | { kind: 'asset'; assetId: number | null }
type AccountLoad = { status: 'loading' | 'error' } | { status: 'ready'; account: Account }

export function AccountActivityPage({ view }: { view: View['kind'] }) {
  const { id, assetId } = useParams()
  const accountId = positiveID(id)
  const asset = positiveID(assetId)

  if (accountId === null) {
    return (
      <>
        <BackLink to="/accounts" label="Accounts" />
        <p role="alert" className="mt-4 text-sm text-red-700">Invalid account.</p>
      </>
    )
  }

  const selected: View = view === 'asset' ? { kind: 'asset', assetId: asset } : { kind: view }
  return <AccountActivity key={accountId} accountId={accountId} view={selected} />
}

function positiveID(value: string | undefined) {
  const id = Number(value)
  return value && /^\d+$/.test(value) && Number.isSafeInteger(id) && id > 0 ? id : null
}

function AccountActivity({ accountId, view }: { accountId: number; view: View }) {
  const [load, setLoad] = useState<AccountLoad>({ status: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let active = true
    getAccount(accountId)
      .then((account) => { if (active) setLoad({ status: 'ready', account }) })
      .catch(() => { if (active) setLoad({ status: 'error' }) })
    return () => { active = false }
  }, [accountId, attempt])

  if (load.status !== 'ready') {
    return (
      <>
        <BackLink to="/accounts" label="Accounts" />
        {load.status === 'loading' ? (
          <p role="status" className="mt-4 text-sm text-gray-500">Loading account…</p>
        ) : (
          <div role="alert" className="mt-4 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
            Could not load this account.{' '}
            <button type="button" className="min-h-10 font-medium underline" onClick={() => {
              setLoad({ status: 'loading' })
              setAttempt((previous) => previous + 1)
            }}>Try again</button>
          </div>
        )}
      </>
    )
  }

  const { account } = load
  const refreshAccount = () => setAttempt((previous) => previous + 1)
  const transactionsPath = accountTransactionsHref(account.id)
  if ((view.kind === 'holdings' || view.kind === 'asset') && !isBrokerage(account)) return <Navigate to={transactionsPath} replace />
  if (view.kind === 'asset') {
    return view.assetId === null ? (
      <>
        <BackLink to={accountHoldingsHref(account.id)} label="Holdings" />
        <p role="alert" className="mt-4 text-sm text-red-700">Invalid asset.</p>
      </>
    ) : <AssetActivity key={view.assetId} account={account} assetId={view.assetId} refreshAccount={refreshAccount} />
  }

  return (
    <>
      <BackLink to="/accounts" label="Accounts" />
      <section aria-label={`Account ${account.name}`}>
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
          <PageTitle key={view.kind} title={account.name} />
          {view.kind !== 'holdings' && !account.holdings_pending && (
            <div className="flex flex-wrap items-center gap-1.5 text-sm text-gray-600">
              <span>Balance</span>
              <div aria-label="Account balance" className="font-semibold text-gray-900">
                <LedgerBalance account={account} />
              </div>
              {!account.balance_complete && <PartialBadge />}
            </div>
          )}
        </div>
        <nav aria-label="Account views" className="my-3 flex flex-wrap gap-x-4 border-b border-gray-200 text-sm">
          <NavLink end to={transactionsPath} className={viewLink}>Transactions</NavLink>
          {isBrokerage(account) && <NavLink to={accountHoldingsHref(account.id)} className={viewLink}>Holdings</NavLink>}
          {view.kind === 'reconciliation' && (
            <NavLink to={`${transactionsPath}/reconciliation`} className={viewLink}>Reconciliation</NavLink>
          )}
        </nav>
        {view.kind !== 'reconciliation' && (
          <Link to={`${transactionsPath}/reconciliation`} className={`mb-3 flex min-h-10 flex-wrap items-center gap-x-2 rounded-md px-3 py-2 text-sm ${account.needs_attention ? 'bg-amber-50 text-amber-900' : 'bg-gray-50 text-gray-600'}`}>
            <span className="font-medium">Reconciliation</span>
            {account.last_observed_balance != null && (
              account.card_balance
                ? <span>Bank reported <AccountBalance liability balance={account.last_observed_balance} currency={account.currency} /> {account.last_observed_at && <TimeAgo when={account.last_observed_at} />}</span>
                : <span className="wrap-anywhere">{isBrokerage(account) ? 'Reported cash' : 'Reported'} {account.last_observed_balance} {account.currency}</span>
            )}
            {account.balance_unconfirmed && <span>Missing report · unverified</span>}
            <span className="font-medium underline">{account.needs_attention
              ? 'Review differences'
              : account.statement_status === 'unverified'
                ? (account.card_balance?.statement_day ? 'Statement confirmed · ' + account.card_balance.statement_day : 'Statement not verified')
                : account.last_observed_at && !account.balance_unconfirmed && !account.holdings_notice
                ? `Matched · ${account.last_observed_at.slice(0, 10)}`
                : 'View history'}</span>
          </Link>
        )}
      </section>
      {view.kind === 'transactions' && <TransactionsPage scope={{ account, refreshAccount }} />}
      {view.kind === 'holdings' && <AccountHoldings account={account} refreshAccount={refreshAccount} />}
      {view.kind === 'reconciliation' && <ReconciliationPage key={account.id} account={account} refreshAccount={refreshAccount} />}
    </>
  )
}

const viewLink = 'inline-flex min-h-11 items-center border-b-2 border-transparent font-medium text-gray-600 hover:text-indigo-700 aria-[current=page]:border-indigo-600 aria-[current=page]:text-indigo-700 focus-visible:outline-2 focus-visible:outline-indigo-600'

function BackLink({ to, label }: { to: string; label: string }) {
  return (
    <Link to={to} className="inline-flex min-h-11 items-center gap-1 rounded-sm text-sm text-gray-600 hover:text-indigo-700 focus-visible:outline-2 focus-visible:outline-indigo-600">
      <ArrowLeft size={14} aria-hidden="true" /> Back to {label}
    </Link>
  )
}

function PageTitle({ title }: { title: string }) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => { heading.current?.focus({ preventScroll: true }) }, [title])
  return <h1 ref={heading} tabIndex={-1} className="wrap-anywhere text-2xl font-semibold text-gray-900 focus:outline-none">{title}</h1>
}

function AssetActivity({ account, assetId, refreshAccount }: { account: Account; assetId: number; refreshAccount: () => void }) {
  const { assets, loaded, error, fetch } = useAssetsStore()
  const position = account.positions?.find((item) => item.asset_id === assetId)
  const asset = position ?? assets.find((item) => item.id === assetId)
  useEffect(() => {
    if (!position) void fetch()
  }, [fetch, position])

  return (
    <>
      <BackLink to={accountHoldingsHref(account.id)} label="Holdings" />
      {asset ? (
        <>
          <PageTitle title={asset.symbol} />
          <p className="mb-4 mt-1 text-sm text-gray-600">
            {asset.display_name && asset.display_name !== asset.symbol ? `${asset.display_name} · ` : ''}
            {assetKindLabel(asset.kind)} · {account.name}
          </p>
          <TransactionsPage scope={{ account, assetId, refreshAccount }} />
        </>
      ) : loaded ? (
        <p role="alert" className="mt-4 text-sm text-red-700">Asset not found.</p>
      ) : error ? (
        <div role="alert" className="mt-4 text-sm text-red-700">
          Could not load this asset.{' '}
          <button type="button" className="min-h-10 font-medium underline" onClick={() => { void fetch() }}>Try again</button>
        </div>
      ) : (
        <p role="status" className="mt-4 text-sm text-gray-500">Loading asset…</p>
      )}
    </>
  )
}
