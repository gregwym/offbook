import { useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { ChevronRight, CircleCheck, Plus, Upload, X } from 'lucide-react'
import { listItems } from '../api/plaid'
import { AccountBalance } from '../components/AccountBalance'
import { AccountVisibilityChip } from '../components/AccountVisibilityChip'
import { AccountFigure } from '../components/accounts/AccountFigure'
import { AccountIcon } from '../components/accounts/AccountIcon'
import { type AccountAction, AccountDialog, AccountMenu } from '../components/accounts/AccountMenu'
import { ReportedProvenance } from '../components/accounts/ReportedProvenance'
import { Subtotals } from '../components/accounts/Totals'
import { AttentionLink } from '../components/AttentionLink'
import { CardHeader } from '../components/CardHeader'
import { DetailLink } from '../components/DetailLink'
import { LoadFailed } from '../components/LoadFailed'
import { PageHeader } from '../components/PageHeader'
import { PartialBadge } from '../components/PartialBadge'
import { PriceDate } from '../components/PriceDate'
import { Stat, Stats } from '../components/Stats'
import { SyncStatusPill } from '../components/SyncStatusPill'
import { accountHoldingsHref, accountTransactionsHref, isBrokerage } from '../lib/accountActions'
import { groupAccounts, institutionLabel, summarizeAccounts } from '../lib/accountGroups'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { needsNotice } from '../lib/syncAge'
import { useAccountsStore } from '../store/accountsStore'
import { useScopeStore } from '../store/scopeStore'
import { type Account, accountTypeLabel, isLiabilityType } from '../types/account'

type CreatedAccount = { id: number; name: string }

// One grid for the head and every row. In a narrow list each row is its own
// grid: the name and the balance, and a line below for sharing and for a
// connection that needs notice.
const ALONE = '@3xl:grid-cols-[minmax(0,1.8fr)_minmax(0,1fr)_minmax(0,1fr)_auto]'
const SHARING = '@3xl:grid-cols-[minmax(0,1.7fr)_minmax(0,1fr)_auto_minmax(0,1fr)_auto]'
const ROW = 'grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 px-3.5 md:px-5 @3xl:col-span-full @3xl:grid-cols-subgrid @3xl:gap-x-5'

// AccountsPage lists every account by kind, with what each is worth.
export function AccountsPage() {
  const { accounts, loaded, error, fetch } = useAccountsStore()
  // Without a household there is nobody to share with, so nothing about
  // sharing shows.
  const householdId = useScopeStore((s) => s.householdId)
  const [dialog, setDialog] = useState<{ action: AccountAction; account: Account } | null>(null)
  // A manual account just created on /accounts/add (#520): confirm it and
  // offer importing its transactions as the next step. Read once from router
  // state, then cleared so a reload doesn't show it again.
  const location = useLocation()
  const navigate = useNavigate()
  const created = (location.state as { created?: CreatedAccount } | null)?.created
  const [justCreated, setJustCreated] = useState<CreatedAccount | null>(created ?? null)
  useEffect(() => {
    if (created) navigate(location.pathname, { replace: true, state: null })
  }, [created, location.pathname, navigate])
  const createdAccount = justCreated && accounts.find((a) => a.id === justCreated.id)

  useEffect(() => { void fetch() }, [fetch])

  // Linked accounts name their institution through the Plaid item (#655).
  const hasLinked = accounts.some((a) => a.plaid_item_id)
  const [plaidNames, setPlaidNames] = useState<Map<string, string>>(() => new Map())
  useEffect(() => {
    if (!hasLinked) return
    listItems()
      .then(({ items }) => setPlaidNames(new Map(items.flatMap((it) => it.institution_name ? [[it.plaid_item_id, it.institution_name]] : []))))
      .catch(() => { /* the label falls back to "Linked bank" */ })
  }, [hasLinked])

  const groups = useMemo(() => groupAccounts(accounts), [accounts])
  const summary = useMemo(() => summarizeAccounts(accounts), [accounts])
  const sharing = householdId != null

  return (
    <div>
      <PageHeader title="Accounts">
        <Link to="/accounts/add" className="btn btn-primary"><Plus size={16} /> Add account</Link>
      </PageHeader>

      {error && loaded && <div role="alert" className="note note-error mb-4">{error}</div>}

      {justCreated && (
        <div role="status" className="note note-ok mb-4 flex items-start gap-3">
          <CircleCheck size={18} className="mt-0.5 shrink-0" aria-hidden="true" />
          <div className="min-w-0 flex-1">
            <div className="font-semibold">{justCreated.name} added.</div>
            <div className="mt-0.5">Next, bring in its transactions: import a statement from your bank (CSV, PDF or photo).</div>
            <button
              type="button"
              onClick={() => createdAccount && setDialog({ action: 'import', account: createdAccount })}
              disabled={!createdAccount}
              className="btn btn-primary mt-3"
            >
              <Upload size={16} /> Import transactions
            </button>
          </div>
          <button type="button" onClick={() => setJustCreated(null)} aria-label="Dismiss" className="icon-btn"><X size={16} /></button>
        </div>
      )}

      {error && !loaded ? (
        <LoadFailed what="your accounts" retry={() => void fetch()} />
      ) : accounts.length === 0 ? (
        <div className="card empty">
          {!loaded ? 'Loading…' : (
            <>
              <p className="font-semibold text-ink">No accounts yet.</p>
              <p className="mt-1">Connect a bank or add one manually.</p>
              <Link to="/accounts/add" className="btn btn-primary mt-4"><Plus size={16} /> Add your first account</Link>
            </>
          )}
        </div>
      ) : (
        <div className="space-y-4">
          {summary ? (
            <div className="card card-pad">
              <Stats label="Accounts summary">
                <Stat label="Assets"><AccountBalance balance={summary.assets} currency={summary.currency} />{!summary.complete && <PartialBadge />}</Stat>
                <Stat label="Liabilities"><AccountBalance liability balance={summary.liabilities} currency={summary.currency} /></Stat>
                <Stat label="Net worth"><AccountBalance balance={summary.netWorth} currency={summary.currency} />{!summary.complete && <PartialBadge />}</Stat>
              </Stats>
            </div>
          ) : (
            <p className="note">
              Your accounts use more than one currency. <Link to="/insights" className="link">See net worth in one currency on Insights</Link>
            </p>
          )}

          <section aria-label="Account list" className="card overflow-clip">
            <div className="px-3.5 py-3 md:px-5">
              <CardHeader
                title={`${accounts.length} account${accounts.length === 1 ? '' : 's'}`}
                detail={hasLinked ? { label: 'Linked Institutions', to: RECONNECT_PATH } : undefined}
              />
            </div>
            <div className="@container">
              <div role="table" aria-label="Accounts" className={`@3xl:grid ${sharing ? SHARING : ALONE}`}>
                <div role="row" className={`table-head min-h-9 @max-3xl:hidden ${ROW}`}>
                  <span role="columnheader">Account</span>
                  <span role="columnheader">Connection</span>
                  {sharing && <span role="columnheader">Household visibility</span>}
                  <span role="columnheader" className="text-right">Balance</span>
                  <span role="columnheader" className="w-15.5"><span className="sr-only">Actions</span></span>
                </div>
                {groups.map((g) => (
                  <div key={g.key} role="rowgroup" aria-label={g.label} className="border-line @3xl:col-span-full @3xl:grid @3xl:grid-cols-subgrid nth-[n+3]:border-t @max-3xl:border-t">
                    <div role="row" className={`min-h-10 bg-canvas py-2 ${ROW}`}>
                      <span role="rowheader" className="text-[0.8125rem] font-semibold text-body @3xl:col-span-2">
                        {g.label} <span className="ml-1 text-xs font-normal text-sub">{g.accounts.length}</span>
                      </span>
                      <span role="cell" aria-label={`${g.label} total`} className={`text-right text-[0.8125rem] font-semibold text-body @max-3xl:col-span-2 @max-3xl:pr-10.5 ${sharing ? '@3xl:col-start-4' : '@3xl:col-start-3'}`}>
                        <Subtotals totals={g.subtotals} liability={g.key === 'credit' || g.key === 'loans'} />
                      </span>
                    </div>
                    {g.accounts.map((a) => (
                      <AccountRow
                        key={a.id}
                        account={a}
                        institution={institutionLabel(a, plaidNames)}
                        householdId={householdId}
                        onSelect={(action) => setDialog({ action, account: a })}
                      />
                    ))}
                  </div>
                ))}
              </div>
            </div>
          </section>
        </div>
      )}

      {dialog && (
        <AccountDialog
          account={dialog.account}
          action={dialog.action}
          onClose={() => setDialog(null)}
          onChange={() => {
            if (dialog.action === 'import') setJustCreated(null)
            void fetch()
          }}
        />
      )}
    </div>
  )
}

function AccountRow({ account: a, institution, householdId, onSelect }: {
  account: Account
  institution: string
  householdId: number | null
  onSelect: (action: AccountAction) => void
}) {
  // A manual account's institution is often the word "Manual", which the
  // connection says already.
  // Cards and loans stand under a heading that names their kind.
  const about = [institution === 'Manual' ? null : institution, isLiabilityType(a.account_type) ? null : accountTypeLabel(a.account_type), a.last_four ? `••${a.last_four}` : null]
  const notice = needsNotice(a)
  return (
    // The name's link covers the row; the other controls lie above it.
    <div role="row" className={`relative border-t border-line py-3 hover:bg-canvas ${ROW}`}>
      <div role="cell" className="flex min-w-0 items-center gap-3">
        <AccountIcon type={a.account_type} />
        <div className={`min-w-0 ${a.is_active ? '' : 'opacity-60'}`}>
          <DetailLink
            to={isBrokerage(a) ? accountHoldingsHref(a.id) : accountTransactionsHref(a.id)}
            className="wrap-anywhere font-semibold text-ink after:absolute after:inset-0"
          >
            {a.name}
          </DetailLink>
          <div className="text-xs text-sub wrap-anywhere">{about.filter(Boolean).join(' · ')}</div>
        </div>
      </div>
      <div className={`contents ${notice || householdId != null ? '@max-3xl:col-span-full @max-3xl:row-start-2 @max-3xl:relative @max-3xl:z-1 @max-3xl:ml-12 @max-3xl:mt-1.5 @max-3xl:flex @max-3xl:flex-wrap @max-3xl:items-center @max-3xl:gap-1.5 @max-3xl:justify-self-start' : '@max-3xl:hidden'}`}>
        <div role="cell" className={`relative z-1 flex flex-wrap items-center gap-1.5 justify-self-start ${notice ? '' : '@max-3xl:hidden'}`}>
          {!a.is_active && <span className="badge">Inactive</span>}
          {a.needs_attention && <AttentionLink account={a} />}
          {a.last_sync_status === null ? <span className="badge">Manual</span> : <SyncStatusPill account={a} />}
        </div>
        {householdId != null && (
          <div role="cell" className="relative z-1"><AccountVisibilityChip accountID={a.id} householdID={householdId} /></div>
        )}
      </div>
      <div role="cell" className="flex items-center gap-2 justify-self-end text-right font-semibold text-ink @max-3xl:col-start-2 @max-3xl:row-start-1">
        <div className="max-w-52 @max-3xl:max-w-36">
          <AccountFigure account={a} />
          <PriceDate value={a.holdings_pending ? undefined : a.prices_from} label="Oldest price" />
          <div className="font-normal @max-3xl:hidden"><ReportedProvenance account={a} /></div>
        </div>
      </div>
      <div role="cell" className="flex items-center justify-end gap-1 @max-3xl:col-start-3 @max-3xl:row-start-1 @max-3xl:-my-1 @max-3xl:-mr-2.5 @max-3xl:w-10">
        <span className="relative z-1"><AccountMenu account={a} onSelect={onSelect} /></span>
        <ChevronRight size={16} aria-hidden="true" className="text-soft @max-3xl:hidden" />
      </div>
    </div>
  )
}
