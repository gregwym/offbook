import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { ArrowRight, CircleCheck, Plus, Upload, X } from 'lucide-react'
import { getAccountChanges } from '../api/dashboard'
import { LINKED_KEY, listItems } from '../api/plaid'
import { AmountDisplay } from '../components/AmountDisplay'
import { AccountFigure } from '../components/accounts/AccountFigure'
import { AccountIcon } from '../components/accounts/AccountIcon'
import { type AccountAction, AccountDialog, AccountMenu } from '../components/accounts/AccountMenu'
import { HiddenAccounts } from '../components/accounts/HiddenAccounts'
import { Subtotals } from '../components/accounts/Totals'
import { AttentionLink } from '../components/AttentionLink'
import { DetailLink } from '../components/DetailLink'
import { HouseholdAccountLedger } from '../components/HouseholdAccountLedger'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { ScopeSwitch } from '../components/ScopeSwitch'
import { Stat, Stats } from '../components/Stats'
import { SyncStatusPill } from '../components/SyncStatusPill'
import { StaleNote } from '../components/StaleNote'
import { useAnswer, useLastAnswer, useOnReturn } from '../hooks/useAnswer'
import { useBook } from '../hooks/useBook'
import { type HouseholdAccount, useHouseholdAccounts } from '../hooks/useHouseholdAccounts'
import { accountHoldingsHref, accountTransactionsHref, isBrokerage } from '../lib/accountActions'
import { groupAccounts, institutionLabel, summarizeAccounts } from '../lib/accountGroups'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { addDays } from '../lib/period'
import { needsNotice, syncNeedsNotice } from '../lib/syncAge'
import { todayISO } from '../lib/today'
import { accountsKey, useAccountsStore } from '../store/accountsStore'
import { useAuthStore } from '../store/authStore'
import { type Account, accountTypeLabel, isLiabilityType } from '../types/account'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL } from '../types/scope'

type CreatedAccount = { id: number; name: string }

// One grid for the head and every row. In a narrow list each row is its own
// grid: the name, and the balance over its change. What needs attention takes
// a line below, and only then.
const TABLE = '@3xl:grid-cols-[minmax(0,1.7fr)_minmax(0,1.2fr)_minmax(0,0.9fr)_minmax(0,1fr)_auto]'
const ROW = 'grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 px-3.5 md:px-5 @3xl:col-span-full @3xl:grid-cols-subgrid @3xl:gap-x-5'

// Today and the 29 days before it.
const CHANGE_DAYS = 30

type Changes = Map<number, string> | undefined

// AccountsPage lists every account by kind, with what each is worth and how far
// that moved lately. A connection shows only when something is wrong with it;
// the account's own page has the rest (#1098).
export function AccountsPage() {
  const { scope, householdMissing } = useBook()
  if (householdMissing) {
    return (
      <div>
        <PageHeader title="Accounts" scope={<ScopeSwitch />} />
        <NoHousehold />
      </div>
    )
  }
  return scope === SCOPE_HOUSEHOLD ? <HouseholdAccountsPage /> : <PersonalAccountsPage />
}

function PersonalAccountsPage() {
  const { accounts, hidden, loaded, error, filter, fetch, fetchHidden, setHidden } = useAccountsStore()
  const answer = useLastAnswer(accountsKey(filter))
  const stale = answer?.error != null && answer.data !== undefined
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

  const load = useCallback(() => { void fetch(); void fetchHidden() }, [fetch, fetchHidden])
  useEffect(load, [load])
  useOnReturn(load)

  // Linked accounts name their institution through the Plaid item (#655).
  const hasLinked = accounts.some((a) => a.plaid_item_id)
  const namesInstitutions = hasLinked || !!hidden?.some((a) => a.plaid_item_id)
  // Until it is read, the label is "Linked bank".
  const { data: linked } = useAnswer(namesInstitutions ? LINKED_KEY : null, listItems)
  const plaidNames = useMemo(
    () => new Map(linked?.items.flatMap((it) => it.institution_name ? [[it.plaid_item_id, it.institution_name]] : [])),
    [linked],
  )

  const groups = useMemo(() => groupAccounts(accounts), [accounts])
  const summary = useMemo(() => summarizeAccounts(accounts), [accounts])

  const since = addDays(todayISO(), 1 - CHANGE_DAYS)
  const moves = useAnswer(
    accounts.length > 0 ? `${SCOPE_PERSONAL}/accounts/changes/${since}` : null,
    () => getAccountChanges(SCOPE_PERSONAL, since),
  )
  const changes: Changes = useMemo(() => moves.data && new Map(moves.data.map((r) => [r.account_id, r.change])), [moves.data])

  return (
    <div>
      <PageHeader title="Accounts" scope={<ScopeSwitch />}>
        <Link to="/accounts/add" className="btn btn-primary"><Plus size={16} /> Add account</Link>
      </PageHeader>

      {stale && <StaleNote answers={[answer]} retry={load} />}
      {error && loaded && !stale && <div role="alert" className="note note-error mb-4">{error}</div>}

      {justCreated && (
        <div role="status" className="note note-ok mb-4 flex items-start gap-3">
          <CircleCheck size={18} className="mt-0.5 shrink-0" aria-hidden="true" />
          <div className="min-w-0 flex-1">
            <div className="font-semibold">{justCreated.name} added.</div>
            {createdAccount?.account_type === 'fixed_asset' ? (
              <div className="mt-0.5">You can update its value or attach a loan to it any time.</div>
            ) : (
              <>
                <div className="mt-0.5">Next, bring in its transactions: import a statement from your bank (CSV, PDF or photo).</div>
                <button
                  type="button"
                  onClick={() => createdAccount && setDialog({ action: 'import', account: createdAccount })}
                  disabled={!createdAccount}
                  className="btn btn-primary mt-3"
                >
                  <Upload size={16} /> Import transactions
                </button>
              </>
            )}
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
              <p className="font-semibold text-ink">{hidden?.length ? 'All your accounts are hidden.' : 'No accounts yet.'}</p>
              <p className="mt-1">Connect a bank or add one manually.</p>
              <Link to="/accounts/add" className="btn btn-primary mt-4"><Plus size={16} /> {hidden?.length ? 'Add account' : 'Add your first account'}</Link>
            </>
          )}
        </div>
      ) : (
        <div className="space-y-4">
          {summary ? (
            <div className="card card-pad">
              <Stats label="Accounts summary">
                <Stat label="Assets"><Subtotals totals={[summary.assets]} liability={false} /></Stat>
                <Stat label="Liabilities"><Subtotals totals={[summary.liabilities]} liability={true} /></Stat>
                <Stat label="Net worth"><Subtotals totals={[summary.netWorth]} liability={false} /></Stat>
              </Stats>
            </div>
          ) : (
            <p className="note">
              Your accounts use more than one currency. <Link to="/insights" className="link">See net worth in one currency on Insights</Link>
            </p>
          )}

          <section aria-label="Account list" className="card overflow-clip">
            <div className="@container">
              <div className="flex min-h-15 items-center justify-between gap-3 px-3.5 py-3 md:px-5">
                <div>
                  <h2 className="card-title">{accounts.length} account{accounts.length === 1 ? '' : 's'}</h2>
                  <p className="text-xs text-sub @3xl:hidden">Balance · Change last {CHANGE_DAYS} days</p>
                </div>
                {hasLinked && <DetailLink to={RECONNECT_PATH} className="link inline-flex min-h-10 items-center gap-1.5 text-[0.8125rem]">Linked Institutions <ArrowRight size={15} aria-hidden="true" /></DetailLink>}
              </div>
              {moves.error != null && <div className="px-3.5 pb-3 md:px-5"><LoadFailed what="the recent changes" retry={() => void moves.reload()} /></div>}
              <div role="table" aria-label="Accounts" className={`@3xl:grid ${TABLE}`}>
                <div role="row" className={`table-head min-h-9 @max-3xl:hidden ${ROW}`}>
                  <span role="columnheader">Account</span>
                  <span role="columnheader">Attention</span>
                  <span role="columnheader" className="text-right">Last {CHANGE_DAYS} days</span>
                  <span role="columnheader" className="text-right">Balance</span>
                  <span role="columnheader" className="w-10"><span className="sr-only">Actions</span></span>
                </div>
                {groups.map((g) => (
                  <div key={g.key} role="rowgroup" aria-label={g.label} className="border-line @3xl:col-span-full @3xl:grid @3xl:grid-cols-subgrid nth-[n+3]:border-t @max-3xl:border-t">
                    <div role="row" className={`min-h-10 bg-canvas py-2 ${ROW}`}>
                      <span role="rowheader" className="text-[0.8125rem] font-semibold text-body @3xl:col-span-3">
                        {g.label} <span className="ml-1 text-xs font-normal text-sub">{g.accounts.length}</span>
                      </span>
                      <span role="cell" aria-label={`${g.label} total`} className="text-right text-[0.8125rem] font-semibold text-body @max-3xl:col-span-2 @max-3xl:pr-10.5 @3xl:col-start-4">
                        <Subtotals totals={g.subtotals} liability={g.key === 'credit' || g.key === 'loans'} />
                      </span>
                    </div>
                    {g.accounts.map((a) => (
                      <AccountRow
                        key={a.id}
                        account={a}
                        institution={institutionLabel(a, plaidNames)}
                        changes={changes}
                        onSelect={(action) => setDialog({ action, account: a })}
                        onHide={() => void setHidden(a.id, true).catch(() => { /* shown above the list */ })}
                      />
                    ))}
                  </div>
                ))}
              </div>
            </div>
          </section>
        </div>
      )}

      {hidden && hidden.length > 0 && <HiddenAccounts accounts={hidden} plaidNames={plaidNames} onShow={(a) => setHidden(a.id, false)} />}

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

function HouseholdAccountsPage() {
  const { accounts, loaded: ownLoaded, error: ownError, fetch } = useAccountsStore()
  const meID = useAuthStore((s) => s.user?.id ?? null)
  const householdAccounts = useHouseholdAccounts()
  const { all: shared, answer: sharedAnswer } = householdAccounts
  const [ledger, setLedger] = useState<HouseholdAccount | null>(null)

  const reloadShared = sharedAnswer.reload
  const load = useCallback(() => {
    void fetch()
    void reloadShared()
  }, [fetch, reloadShared])
  useEffect(load, [load])
  useOnReturn(load)
  const shownLedger = ledger && shared.some((a) => a.id === ledger.id) ? ledger : null

  const since = addDays(todayISO(), 1 - CHANGE_DAYS)
  const sharedMoves = useAnswer(
    shared.length > 0 ? `${SCOPE_HOUSEHOLD}/accounts/changes/${since}` : null,
    () => getAccountChanges(SCOPE_HOUSEHOLD, since),
  )
  const ownMoves = useAnswer(
    accounts.length > 0 ? `${SCOPE_PERSONAL}/accounts/changes/${since}` : null,
    () => getAccountChanges(SCOPE_PERSONAL, since),
  )
  const sharedChanges: Changes = useMemo(
    () => sharedMoves.data && new Map(sharedMoves.data.map((r) => [r.account_id, r.change])),
    [sharedMoves.data],
  )
  const ownChanges: Changes = useMemo(
    () => ownMoves.data && new Map(ownMoves.data.map((r) => [r.account_id, r.change])),
    [ownMoves.data],
  )
  const groups = useMemo(() => groupAccounts(shared), [shared])
  const summary = useMemo(() => summarizeAccounts(shared), [shared])
  const counted = useMemo(() => new Set(shared.map((a) => a.id)), [shared])
  const notShared = useMemo(() => accounts.filter((a) => !counted.has(a.id)), [accounts, counted])
  const lastAnswer = useLastAnswer(`${SCOPE_HOUSEHOLD}/household-accounts`)
  const stale = lastAnswer?.error != null && lastAnswer.data !== undefined
  const loading = sharedAnswer.data === undefined && sharedAnswer.error == null
  const failed = sharedAnswer.error != null && sharedAnswer.data === undefined
  const ownerLabel = (ownerID: number) => ownerID === meID ? 'You' : 'Household member'
  const changeOf = (a: HouseholdAccount, changes: Changes) => {
    if (!changes || !a.balance_complete) return undefined
    return changes.get(a.id)
  }
  const moved = (change: string | undefined, known: boolean, currency: string) => change !== undefined
    ? <AmountDisplay amount={change} currency={currency} signed={Number(change) !== 0} showPlus />
    : known && <span className="text-sub" title="Not known for all of these days">—</span>

  return (
    <div>
      <PageHeader title="Accounts" scope={<ScopeSwitch />}>
        <Link to="/settings/household" className="btn">Sharing settings</Link>
      </PageHeader>

      {stale && <StaleNote answers={[lastAnswer]} retry={load} />}
      {ownError && ownLoaded && !stale && (
        <div role="alert" className="note note-error mb-4">{ownError}</div>
      )}

      {failed ? (
        <LoadFailed what="your household accounts" retry={() => void sharedAnswer.reload()} />
      ) : loading ? (
        <div className="card empty">Loading…</div>
      ) : (
        <div className="space-y-4">
          {summary ? (
            <div className="card card-pad">
              <Stats label="Accounts summary">
                <Stat label="Assets"><Subtotals totals={[summary.assets]} liability={false} /></Stat>
                <Stat label="Liabilities"><Subtotals totals={[summary.liabilities]} liability={true} /></Stat>
                <Stat label="Net worth"><Subtotals totals={[summary.netWorth]} liability={false} /></Stat>
              </Stats>
            </div>
          ) : shared.length > 0 ? (
            <p className="note">
              Your household accounts use more than one currency. <Link to="/h/insights" className="link">See net worth in one currency on Insights</Link>
            </p>
          ) : null}

          {shared.length === 0 ? (
            <div className="card empty">
              <p className="font-semibold text-ink">No shared accounts yet.</p>
              <p className="mt-1">Choose which accounts to share in <Link to="/settings/household" className="link">Household settings</Link>.</p>
            </div>
          ) : (
            <section aria-label="Household account list" className="card overflow-clip">
              <div className="@container">
                <div className="flex min-h-15 items-center justify-between gap-3 px-3.5 py-3 md:px-5">
                  <div>
                    <h2 className="card-title">{shared.length} account{shared.length === 1 ? '' : 's'}</h2>
                    <p className="text-xs text-sub @3xl:hidden">Balance · Change last {CHANGE_DAYS} days</p>
                  </div>
                </div>
                {sharedMoves.error != null && <div className="px-3.5 pb-3 md:px-5"><LoadFailed what="the recent changes" retry={() => void sharedMoves.reload()} /></div>}
                <div role="table" aria-label="Household accounts" className={`@3xl:grid ${TABLE}`}>
                  <div role="row" className={`table-head min-h-9 @max-3xl:hidden ${ROW}`}>
                    <span role="columnheader">Account</span>
                    <span role="columnheader" />
                    <span role="columnheader" className="text-right">Last {CHANGE_DAYS} days</span>
                    <span role="columnheader" className="text-right">Balance</span>
                    <span role="columnheader" className="w-10"><span className="sr-only">Actions</span></span>
                  </div>
                  {groups.map((g) => (
                    <div key={g.key} role="rowgroup" aria-label={g.label} className="border-line @3xl:col-span-full @3xl:grid @3xl:grid-cols-subgrid nth-[n+3]:border-t @max-3xl:border-t">
                      <div role="row" className={`min-h-10 bg-canvas py-2 ${ROW}`}>
                        <span role="rowheader" className="text-[0.8125rem] font-semibold text-body @3xl:col-span-3">
                          {g.label} <span className="ml-1 text-xs font-normal text-sub">{g.accounts.length}</span>
                        </span>
                        <span role="cell" aria-label={`${g.label} total`} className="text-right text-[0.8125rem] font-semibold text-body @max-3xl:col-span-2 @max-3xl:pr-10.5 @3xl:col-start-4">
                          <Subtotals totals={g.subtotals} liability={g.key === 'credit' || g.key === 'loans'} />
                        </span>
                      </div>
                      {g.accounts.map((a) => {
                        const row = a as HouseholdAccount
                        const own = row.owner_user_id === meID
                        const name = own
                          ? <DetailLink to={isBrokerage(row) ? accountHoldingsHref(row.id) : accountTransactionsHref(row.id)} className="wrap-anywhere font-semibold text-ink after:absolute after:inset-0">{row.name}</DetailLink>
                          : row.visibility === 'full_read'
                            ? <button type="button" onClick={() => setLedger(row)} className="wrap-anywhere text-left font-semibold text-ink after:absolute after:inset-0">{row.name}</button>
                            : <span className="wrap-anywhere font-semibold text-ink">{row.name}</span>
                        const change = changeOf(row, sharedChanges)
                        const known = sharedMoves.data !== undefined
                        return (
                          <div key={row.id} role="row" className={`relative border-t border-line py-3 hover:bg-canvas ${ROW}`}>
                            <div role="cell" className="flex min-w-0 items-center gap-3">
                              <AccountIcon type={row.account_type} />
                              <div className="min-w-0">
                                {name}
                                <div className="text-xs text-sub wrap-anywhere">
                                  {ownerLabel(row.owner_user_id)}
                                  {!isLiabilityType(row.account_type) && <span className="@max-3xl:hidden"> · {accountTypeLabel(row.account_type)}</span>}
                                </div>
                              </div>
                            </div>
                            <div role="cell" className="@max-3xl:hidden" />
                            <div role="cell" className="justify-self-end text-right text-[0.8125rem] @max-3xl:hidden">
                              {moved(change, known, row.currency)}
                            </div>
                            <div role="cell" className="max-w-52 justify-self-end text-right font-semibold text-ink @max-3xl:col-start-2 @max-3xl:row-start-1 @max-3xl:max-w-36">
                              <AccountFigure account={row} />
                              <div className="text-xs font-normal @3xl:hidden">{moved(change, known, row.currency)}</div>
                            </div>
                            <div role="cell" className="@max-3xl:hidden" />
                          </div>
                        )
                      })}
                    </div>
                  ))}
                </div>
              </div>
            </section>
          )}

          {notShared.length > 0 && (
            <section aria-label="Not shared accounts" className="pt-2">
              <h2 className="text-base font-semibold text-ink">Not shared</h2>
              <p className="mt-0.5 text-xs text-sub">Only you see these. They are not in household figures. Open one to change its sharing.</p>
              <div className="card mt-2 overflow-clip">
                <div className="@container">
                  {ownMoves.error != null && <div className="px-3.5 pb-3 md:px-5"><LoadFailed what="the recent changes" retry={() => void ownMoves.reload()} /></div>}
                  <div role="table" aria-label="Not shared accounts" className={`@3xl:grid ${TABLE}`}>
                    {notShared.map((a) => {
                      const change = a.balance_complete ? ownChanges?.get(a.id) : undefined
                      const known = ownMoves.data !== undefined
                      return (
                        <div key={a.id} role="row" className={`relative border-t border-line py-3 first:border-t-0 hover:bg-canvas ${ROW}`}>
                          <div role="cell" className="flex min-w-0 items-center gap-3">
                            <AccountIcon type={a.account_type} />
                            <div className="min-w-0">
                              <DetailLink
                                to={isBrokerage(a) ? accountHoldingsHref(a.id) : accountTransactionsHref(a.id)}
                                className="wrap-anywhere font-semibold text-ink after:absolute after:inset-0"
                              >
                                {a.name}
                              </DetailLink>
                              <div className="text-xs text-sub wrap-anywhere">
                                You
                                {!isLiabilityType(a.account_type) && <span className="@max-3xl:hidden"> · {accountTypeLabel(a.account_type)}</span>}
                              </div>
                            </div>
                          </div>
                          <div role="cell" className="@max-3xl:hidden" />
                          <div role="cell" className="justify-self-end text-right text-[0.8125rem] @max-3xl:hidden">
                            {moved(change, known, a.currency)}
                          </div>
                          <div role="cell" className="max-w-52 justify-self-end text-right font-semibold text-ink @max-3xl:col-start-2 @max-3xl:row-start-1 @max-3xl:max-w-36">
                            <AccountFigure account={a} />
                            <div className="text-xs font-normal @3xl:hidden">{moved(change, known, a.currency)}</div>
                          </div>
                          <div role="cell" className="@max-3xl:hidden" />
                        </div>
                      )
                    })}
                  </div>
                </div>
              </div>
            </section>
          )}
        </div>
      )}

      {shownLedger && (
        <HouseholdAccountLedger
          key={shownLedger.id}
          account={{ id: shownLedger.id, name: shownLedger.name, account_type: shownLedger.account_type, currency: shownLedger.currency }}
          onClose={() => setLedger(null)}
        />
      )}
    </div>
  )
}

function AccountRow({ account: a, institution, changes, onSelect, onHide }: {
  account: Account
  institution: string
  changes: Changes
  onSelect: (action: AccountAction) => void
  onHide: () => void
}) {
  const known = changes !== undefined
  const change = changes && a.balance_complete ? changes.get(a.id) : undefined
  const moved = change !== undefined
    ? <AmountDisplay amount={change} currency={a.currency} signed={Number(change) !== 0} showPlus />
    : known && <span className="text-sub" title="Not known for all of these days">—</span>
  return (
    // The name's link covers the row; the other controls lie above it.
    <div role="row" className={`relative border-t border-line py-3 hover:bg-canvas ${ROW}`}>
      <div role="cell" className="flex min-w-0 items-center gap-3">
        <AccountIcon type={a.account_type} />
        <div className="min-w-0">
          <DetailLink
            to={isBrokerage(a) ? accountHoldingsHref(a.id) : accountTransactionsHref(a.id)}
            className="wrap-anywhere font-semibold text-ink after:absolute after:inset-0"
          >
            {a.name}
          </DetailLink>
          <div className="text-xs text-sub wrap-anywhere">
            {institution}
            {/* Cards and loans stand under a heading that names their kind; a narrow row leaves it to the icon. */}
            {!isLiabilityType(a.account_type) && <span className="@max-3xl:hidden"> · {accountTypeLabel(a.account_type)}</span>}
            {a.last_four && ` · ••${a.last_four}`}
          </div>
        </div>
      </div>
      <div role="cell" className={`relative z-1 flex flex-wrap items-center gap-1.5 justify-self-start ${needsNotice(a) ? '@max-3xl:col-span-full @max-3xl:row-start-2 @max-3xl:ml-12 @max-3xl:mt-1.5' : '@max-3xl:hidden'}`}>
        {a.needs_attention && <AttentionLink account={a} />}
        {syncNeedsNotice(a) && <SyncStatusPill account={a} />}
      </div>
      <div role="cell" className="justify-self-end text-right text-[0.8125rem] @max-3xl:hidden">
        {moved}
      </div>
      <div role="cell" className="max-w-52 justify-self-end text-right font-semibold text-ink @max-3xl:col-start-2 @max-3xl:row-start-1 @max-3xl:max-w-36">
        <AccountFigure account={a} />
        <div className="text-xs font-normal @3xl:hidden">{moved}</div>
      </div>
      <div role="cell" className="relative z-1 flex justify-end @max-3xl:col-start-3 @max-3xl:row-start-1 @max-3xl:-my-1 @max-3xl:-mr-2.5 @max-3xl:w-10">
        <AccountMenu account={a} onSelect={onSelect} onHide={onHide} />
      </div>
    </div>
  )
}
