import { DetailLink } from '../components/DetailLink'
import { investmentLink } from '../lib/investmentLink'
import { type ReactNode, useEffect, useState } from 'react'
import { isAxiosError } from 'axios'
import { ChartLine, Eye, Upload, Wallet } from 'lucide-react'
import { NavLink, Navigate, useLocation, useNavigate, useParams } from 'react-router-dom'
import { getAccount, listHiddenAccounts } from '../api/accounts'
import { AccountHoldings } from '../components/AccountHoldings'
import { AccountFigure } from '../components/accounts/AccountFigure'
import { type AccountAction, AccountDialog, AccountMenu } from '../components/accounts/AccountMenu'
import { AccountImports } from '../components/accounts/AccountImports'
import { FixedAssetPanel } from '../components/accounts/FixedAssetPanel'
import { LoanPanel } from '../components/loans/LoanPanel'
import { ReportedProvenance } from '../components/accounts/ReportedProvenance'
import { AccountVisibilityChip } from '../components/AccountVisibilityChip'
import { AmountDisplay } from '../components/AmountDisplay'
import { AttentionLink } from '../components/AttentionLink'
import { BackLink } from '../components/BackLink'
import { DateDisplay } from '../components/DateDisplay'
import { Gain } from '../components/Gain'
import { ReportedHoldings } from '../components/HoldingSources'
import { LoadFailed } from '../components/LoadFailed'
import { PageHeader } from '../components/PageHeader'
import { PriceDate } from '../components/PriceDate'
import { Stat, Stats } from '../components/Stats'
import { SyncStatusPill } from '../components/SyncStatusPill'
import { useAnswer } from '../hooks/useAnswer'
import { accountHoldingsHref, accountReconciliationHref, accountTransactionsHref, accountTransactionsTabHref, isBrokerage, isFixedAsset } from '../lib/accountActions'
import { errMsg } from '../lib/errors'
import { priceDigits } from '../lib/money'
import { useTabState } from '../lib/origin'
import { splitVesting } from '../lib/vesting'
import { useAccountsStore } from '../store/accountsStore'
import { useAssetsStore } from '../store/assetsStore'
import { useScopeStore } from '../store/scopeStore'
import { type Account, accountTypeLabel, type HiddenAccount } from '../types/account'
import { assetKindLabel } from '../types/asset'
import type { ImportJob } from '../types/transaction'
import { ReconciliationPage } from './ReconciliationPage'
import { TransactionsPage } from './TransactionsPage'

type View = { kind: 'overview' | 'transactions' | 'holdings' | 'reconciliation' } | { kind: 'asset'; assetId: number | null }
type Read = { account: Account } | { hidden: HiddenAccount }

export function AccountActivityPage({ view }: { view: View['kind'] }) {
  const { id, assetId } = useParams()
  const accountId = positiveID(id)
  const asset = positiveID(assetId)

  if (accountId === null) {
    return (
      <>
        <BackLink to="/accounts" label="Accounts" />
        <p role="alert" className="note note-error">Invalid account.</p>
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

// readAccount finds a hidden account too. It reads as one that is not there;
// only the list of hidden ones knows it.
async function readAccount(id: number): Promise<Read> {
  try {
    return { account: await getAccount(id) }
  } catch (err) {
    const hidden = isAxiosError(err) && err.response?.status === 404
      ? (await listHiddenAccounts().catch(() => [])).find((a) => a.id === id) : undefined
    if (hidden) return { hidden }
    throw err
  }
}

function AccountActivity({ accountId, view }: { accountId: number; view: View }) {
  const navigate = useNavigate()
  const location = useLocation()
  const tab = useTabState()
  const { data: read, error: readError, reload } = useAnswer(`personal/account/${accountId}`, () => readAccount(accountId))
  // Goes up when an action here changed what the open tab lists.
  const [version, setVersion] = useState(0)
  const [action, setAction] = useState<AccountAction | null>(null)
  const [importJob, setImportJob] = useState<ImportJob>()
  const [importList, setImportList] = useState(false)
  // Goes up when a dialog closes: an import may have started or ended in it.
  const [closed, setClosed] = useState(0)
  const setHidden = useAccountsStore((s) => s.setHidden)
  const [hideError, setHideError] = useState<string | null>(null)

  const hide = async (hidden: boolean) => {
    setHideError(null)
    try {
      await setHidden(accountId, hidden)
    } catch (err) {
      setHideError(errMsg(err))
      return
    }
    if (hidden) navigate('/accounts')
    else void reload()
  }
  const hideFailed = hideError && <div role="alert" className="note note-error mb-4">{hideError}</div>

  if (read && 'hidden' in read) {
    return (
      <>
        <BackLink to="/accounts" label="Accounts" />
        <PageHeader focus title={read.hidden.name} sub="Hidden account" />
        {hideFailed}
        <div className="card empty">
          <p className="font-semibold text-ink">This account is hidden{read.hidden.syncing && ' and still syncing'}.</p>
          <p className="mt-1">Offbook leaves it out of every total, list and chart until you show it again.</p>
          <button type="button" onClick={() => void hide(false)} className="btn btn-primary mt-4"><Eye size={16} /> Show account</button>
        </div>
      </>
    )
  }
  if (!read) {
    return (
      <>
        <BackLink to="/accounts" label="Accounts" />
        {readError == null ? (
          <p role="status" className="text-sub">Loading account…</p>
        ) : (
          <div role="alert" className="note note-error">
            Could not load this account.{' '}
            <button type="button" className="min-h-10 font-medium underline" onClick={() => void reload()}>Try again</button>
          </div>
        )}
      </>
    )
  }

  const { account } = read
  // An account already on screen stays there when a later read fails, and says
  // that its figures are the earlier ones.
  const stale = readError != null
  const refreshAccount = () => void reload()
  const outdated = stale && <div className="mb-4"><LoadFailed what="the latest figures for this account" retry={refreshAccount} /></div>
  const transactionsPath = accountTransactionsHref(account.id)
  const ledgerPath = accountTransactionsTabHref(account)
  const loan = account.account_type === 'loan'
  const fixedAsset = isFixedAsset(account)
  const onLedgerPath = location.pathname === `/accounts/${account.id}/transactions`
  const brokerage = isBrokerage(account)
  if ((view.kind === 'holdings' || view.kind === 'asset') && !brokerage) return <Navigate to={transactionsPath} replace />
  // A fixed asset has no holdings, reconciliation or statement ledger of its own.
  if (fixedAsset && view.kind === 'reconciliation') return <Navigate to={transactionsPath} replace />
  // A loan opens on Overview. Old links into its ledger keep their filters and
  // opened transaction; other accounts keep their ledger at /accounts/:id.
  if ((view.kind === 'overview' || view.kind === 'transactions') && loan && !onLedgerPath && location.search) {
    return <Navigate to={`${ledgerPath}${location.search}`} state={location.state} replace />
  }
  if (view.kind === 'transactions' && !loan && !fixedAsset && onLedgerPath) {
    return <Navigate to={`${transactionsPath}${location.search}`} state={location.state} replace />
  }
  const shown: 'overview' | 'transactions' | 'holdings' | 'reconciliation' = view.kind === 'holdings' || view.kind === 'reconciliation'
    ? view.kind
    : (loan || fixedAsset) && !onLedgerPath ? 'overview' : 'transactions'

  const dialog = action && (
    <AccountDialog
      account={account}
      action={action}
      importJob={importJob}
      importList={importList}
      onClose={() => {
        setAction(null)
        setImportJob(undefined)
        setImportList(false)
        setClosed((previous) => previous + 1)
      }}
      onChange={() => {
        refreshAccount()
        setVersion((previous) => previous + 1)
      }}
      onDeleted={() => navigate('/accounts')}
    />
  )
  const imports = fixedAsset ? null : (
    <AccountImports
      accountID={account.id}
      version={version + closed}
      onOpen={(job) => {
        setImportJob(job)
        setImportList(!job)
        setAction('import')
      }}
    />
  )
  const main = brokerage
    ? <button type="button" onClick={() => setAction('trade')} className="btn btn-primary"><ChartLine size={16} /> Record trade</button>
    : fixedAsset
      ? <button type="button" onClick={() => setAction('balance')} className="btn btn-primary"><Wallet size={16} /> Update value</button>
      : <button type="button" onClick={() => setAction('balance')} className="btn btn-primary"><Wallet size={16} /> Update balance</button>

  if (view.kind === 'asset') {
    return view.assetId === null ? (
      <>
        <BackLink to={accountHoldingsHref(account.id)} label="Holdings" />
        <p role="alert" className="note note-error">Invalid asset.</p>
      </>
    ) : (
      <>
        {imports}
        <AssetActivity key={view.assetId} account={account} assetId={view.assetId} version={version} refreshAccount={refreshAccount} outdated={outdated}>{main}</AssetActivity>
        {dialog}
      </>
    )
  }

  return (
    <>
      <BackLink to="/accounts" label="Accounts" />
      <section aria-label={`Account ${account.name}`}>
        <PageHeader
          key={shown}
          focus
          title={account.name}
          sub={[accountTypeLabel(account.account_type), account.last_four && `••${account.last_four}`].filter(Boolean).join(' · ')}
        >
          {/* Reconciliation has its own import, beside what it settles. */}
          {view.kind !== 'reconciliation' && !fixedAsset && <button type="button" onClick={() => setAction('import')} className="btn"><Upload size={16} /> Import</button>}
          {main}
          <AccountMenu account={account} shown={['import', brokerage ? 'trade' : 'balance']} look="icon-btn icon-btn-boxed" onSelect={setAction} onHide={() => void hide(true)} />
        </PageHeader>
        {brokerage && <DetailLink className="link mb-3 inline-flex" to={investmentLink({ account: account.id })}>View performance in Investments</DetailLink>}
        {hideFailed}
        {outdated}
        {imports}
        <Standing account={account} stale={stale} />
        <nav aria-label="Account views" className="tabbar my-4">
          {loan || fixedAsset ? (
            <>
              <NavLink end to={transactionsPath} state={tab(transactionsPath)}>Overview</NavLink>
              <NavLink to={ledgerPath} state={tab(ledgerPath)}>Transactions</NavLink>
            </>
          ) : (
            <NavLink end to={transactionsPath} state={tab(transactionsPath)}>Transactions</NavLink>
          )}
          {brokerage && <NavLink to={accountHoldingsHref(account.id)} state={tab(accountHoldingsHref(account.id))}>Holdings</NavLink>}
          {!fixedAsset && <NavLink to={accountReconciliationHref(account.id)} state={tab(accountReconciliationHref(account.id))}>Reconciliation</NavLink>}
        </nav>
      </section>
      {shown === 'overview' && (fixedAsset ? <FixedAssetPanel account={account} /> : <LoanPanel account={account} version={version} onChanged={refreshAccount} />)}
      {shown === 'transactions' && <TransactionsPage scope={{ account, version, refreshAccount }} />}
      {shown === 'holdings' && <AccountHoldings account={account} refreshAccount={refreshAccount} />}
      {shown === 'reconciliation' && <ReconciliationPage key={version} account={account} refreshAccount={refreshAccount} />}
      {dialog}
    </>
  )
}

// Standing is what the account holds now and how far that can be trusted.
function Standing({ account, stale }: { account: Account; stale: boolean }) {
  const householdId = useScopeStore((s) => s.householdId)
  const fixedAsset = isFixedAsset(account)
  return (
    <div className="card card-pad flex flex-wrap items-end justify-between gap-x-6 gap-y-4">
      <div className="min-w-0">
        <div className="text-[0.8125rem] text-sub">{fixedAsset ? (stale ? 'Last known value' : 'Current value') : (stale ? 'Last known balance' : 'Current balance')}</div>
        <div aria-label={fixedAsset ? 'Current value' : 'Account balance'} className="mt-1 text-[1.75rem] font-semibold leading-tight tracking-[-0.045em] text-ink md:text-[2rem]">
          <AccountFigure account={account} />
        </div>
        <PriceDate value={account.holdings_pending ? undefined : account.prices_from} label="Oldest price" />
        {isBrokerage(account) ? <Composition account={account} /> : <ReportedProvenance account={account} />}
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        <Checked account={account} />
        {account.last_sync_status === null ? <span className="badge">Manual</span> : <SyncStatusPill account={account} />}
        {householdId != null && <AccountVisibilityChip accountID={account.id} householdID={householdId} />}
      </div>
    </div>
  )
}

// Composition says what a brokerage balance adds up. Each holding and the cash
// have reports of their own, so no single one can speak for the total.
function Composition({ account }: { account: Account }) {
  if (account.holdings_notice) return <ReportedProvenance account={{ ...account, last_observed_balance: null }} />
  if (!account.positions || account.holdings_pending) return null
  const held = account.positions.filter((position) => position.kind !== 'fiat')
  const kinds = [...new Set(held.map((position) => position.kind))]
  const stocks = held.some((position) => position.vesting_state) ? 'Vested shares' : 'Stocks'
  const securities = kinds.length === 1 ? kinds[0] === 'equity' ? stocks : assetKindLabel(kinds[0]) : 'Holdings'
  return <div className="mt-0.5 text-xs text-sub">{held.length === 0 ? 'Cash' : `${securities} and cash`}</div>
}

// Checked says how the ledger compares with the last report. A brokerage
// account has a report for each holding, so Reconciliation says it for each.
function Checked({ account: a }: { account: Account }) {
  if (a.needs_attention) return <AttentionLink account={a} />
  if (a.balance_unconfirmed) return <span className="badge badge-warn">Missing report · unverified</span>
  if (a.statement_status === 'unverified') {
    if (a.card_balance?.open_difference) return <span className="badge">Waiting for this period’s statement</span>
    return <span className="badge">{a.card_balance?.statement_day ? <>Statement confirmed · <DateDisplay value={a.card_balance.statement_day} /></> : 'Statement not verified'}</span>
  }
  if (!a.last_observed_at || a.holdings_notice || isBrokerage(a)) return null
  return <span className="badge badge-gain">Matched · <DateDisplay value={a.last_observed_at} /></span>
}

function AssetActivity({ account, assetId, version, refreshAccount, outdated, children }: {
  account: Account
  assetId: number
  version: number
  refreshAccount: () => void
  outdated: ReactNode
  children: ReactNode
}) {
  const { assets, loaded, error, fetch } = useAssetsStore()
  const position = account.positions?.find((item) => item.asset_id === assetId)
  const split = position && splitVesting(position)
  const asset = position ?? assets.find((item) => item.id === assetId)
  useEffect(() => {
    if (!position) void fetch()
  }, [fetch, position])

  return (
    <>
      <BackLink to={accountHoldingsHref(account.id)} label="Holdings" />
      {asset ? (
        <div className="space-y-4">
          <PageHeader
            focus
            title={asset.symbol}
            sub={[asset.display_name !== asset.symbol && asset.display_name, assetKindLabel(asset.kind), account.name].filter(Boolean).join(' · ')}
          >
            {children}
          </PageHeader>
          <DetailLink className="link inline-flex" to={investmentLink({ asset: assetId })}>View {asset.symbol} across accounts</DetailLink>
          {outdated}
          {position && split && (
            <div className="card card-pad">
              <Stats label="Holding">
                <Stat label="Value">{position.value === null ? 'No price yet' : <AmountDisplay amount={position.value} currency={account.currency} />}</Stat>
                <Stat label="Quantity">{split.owned}</Stat>
                {position.price && (
                  <Stat label={<>Price{position.price_as_of && <> · <DateDisplay value={position.price_as_of} /></>}</>}>
                    <AmountDisplay amount={position.price} currency={account.currency} fractionDigits={priceDigits(position.price)} />
                  </Stat>
                )}
                {position.cost && position.gain && (
                  <>
                    <Stat label="Cost"><AmountDisplay amount={position.cost} currency={account.currency} /></Stat>
                    <Stat label="Gain since bought"><Gain gain={position.gain} cost={position.cost} currency={account.currency} /></Stat>
                  </>
                )}
                {split.awards.map((award) => (
                  <Stat key={award.status} label={award.status === 'Unvested' ? 'RSUs, unvested' : award.status}>
                    {award.quantity}
                    <span className="block text-xs font-normal tracking-normal text-sub">{award.value !== null && <><AmountDisplay amount={award.value} currency={account.currency} />, </>}not in value</span>
                  </Stat>
                ))}
              </Stats>
            </div>
          )}
          <ReportedHoldings account={account} assetId={assetId} refreshAccount={refreshAccount} />
          <TransactionsPage scope={{ account, assetId, version, refreshAccount }} />
        </div>
      ) : loaded ? (
        <p role="alert" className="note note-error">Asset not found.</p>
      ) : error ? (
        <div role="alert" className="note note-error">
          Could not load this asset.{' '}
          <button type="button" className="min-h-10 font-medium underline" onClick={() => { void fetch() }}>Try again</button>
        </div>
      ) : (
        <p role="status" className="text-sub">Loading asset…</p>
      )}
    </>
  )
}
