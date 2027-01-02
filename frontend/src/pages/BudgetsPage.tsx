import { useEffect, useMemo, useState } from 'react'
import { PieChart, Plus } from 'lucide-react'
import { useLocation, useSearchParams } from 'react-router-dom'
import { BackLink } from '../components/BackLink'
import { CardHeader } from '../components/CardHeader'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { ScopeSwitch } from '../components/ScopeSwitch'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { StaleNote } from '../components/StaleNote'
import { currentMonth, monthLabel, shiftMonth } from '../lib/month'
import { choiceMonth, periodOf } from '../lib/period'
import { todayISO } from '../lib/today'
import { type BudgetRow, useScopedBudgets } from '../hooks/useScopedBudgets'
import { useCategoriesStore } from '../store/categoriesStore'
import type { Category } from '../types/category'
import { useOrigin } from '../lib/origin'
import { spendingHref } from '../lib/spendingLink'
import { MonthTotals } from '../components/budgets/MonthTotals'
import { BudgetDrawer } from '../components/budgets/BudgetDrawer'
import { BudgetLine } from '../components/budgets/BudgetLine'
import { BudgetFormModal } from '../components/budgets/BudgetFormModal'

export function BudgetsPage() {
  const {
    scope,
    month,
    choice,
    setMonth,
    setChoice,
    rows,
    loaded,
    spendFailed,
    summary,
    summaryFailed,
    loading,
    failed,
    answers,
    canMutate,
    householdMissing,
    create,
    update,
    remove,
    reload,
  } = useScopedBudgets()
  const { categories, fetch: fetchCategories } = useCategoriesStore()
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<BudgetRow | null>(null)
  // In the address, so the way back from its transactions finds it open.
  const [params, setParams] = useSearchParams()
  const origin = useOrigin()
  const { state } = useLocation()
  const openID = Number(params.get('budget'))
  const setOpenID = (id: number | null) => setParams((now) => {
    const next = new URLSearchParams(now)
    if (id == null) next.delete('budget')
    else next.set('budget', String(id))
    return next
  }, { replace: true, state })

  useEffect(() => {
    void fetchCategories()
  }, [fetchCategories])

  // Switching book closes any open drawer or form; the one-visit month link
  // and the open drawer's address parameter are dropped with the switch
  // (ScopeSwitch, AppShell). The shared time and the month it shows stay.
  const [seenScope, setSeenScope] = useState(scope)
  if (seenScope !== scope) {
    setSeenScope(scope)
    setAdding(false)
    setEditing(null)
  }

  const categoriesById = useMemo(() => {
    const m = new Map<number, Category>()
    for (const c of categories) m.set(c.id, c)
    return m
  }, [categories])

  const isHousehold = scope === 'household'
  const day = todayISO()
  const on = month ?? currentMonth()
  const stepMonth = (delta: -1 | 1) => {
    const next = shiftMonth(on, delta)
    setMonth(next >= currentMonth() ? null : next)
  }
  const timeLabel = on === currentMonth() ? 'This month' : on === shiftMonth(currentMonth(), -1) ? 'Last month' : monthLabel(on)
  const pickTime = setChoice
  // A past month (#577) shows active monthly budgets only: a weekly or annual
  // period doesn't line up with a calendar month, and a paused budget has no
  // spend to show.
  const shown = month ? rows.filter((r) => r.period === 'monthly' && r.is_active) : rows
  const notShown = rows.length - shown.length
  // This month (#589): weekly and annual budgets run on their own dates, so
  // they sit apart from the month's budgets and totals.
  const monthly = shown.filter((r) => r.period === 'monthly')
  const other = shown.filter((r) => r.period !== 'monthly')
  const over = monthly.filter((r) => (r.spend?.pct ?? 0) > 1).length
  const missing = [summaryFailed && 'the month’s totals', spendFailed && rows.length > 0 && 'the spending in each budget'].filter(Boolean)
  const opened = rows.find((r) => r.id === openID)

  // Subcategories a group budget also counts (#596).
  const subcategories = (b: BudgetRow) => b.spend?.category_ids.filter((id) => id !== b.category_id) ?? []
  const view = (b: BudgetRow) => ({
    row: b,
    currency: b.spend?.currency ?? 'USD',
    category: categoriesById.get(b.category_id),
    includes: subcategories(b).map((id) => categoriesById.get(id)?.name ?? `#${id}`),
  })
  const list = (budgets: BudgetRow[]) => (
    <ul className="grid gap-x-10 lg:grid-cols-2">
      {budgets.map((b) => <BudgetLine key={b.id} {...view(b)} onOpen={() => setOpenID(b.id)} />)}
    </ul>
  )

  return (
    <div>
      {origin && <BackLink to={origin.path} label={origin.label} />}
      <PageHeader
        title={isHousehold ? 'Shared budgets' : 'Budgets'}
        sub={choiceMonth(choice, day) == null ? `Showing ${monthLabel(on)}` : undefined}
        time={<PeriodPicker name="Budget month" choice={choice} period={periodOf(choice, day)} label={timeLabel} onStep={stepMonth} stepNext={month != null} onChange={pickTime} />}
        scope={<ScopeSwitch />}
      >
        {canMutate && (
          <button type="button" onClick={() => setAdding(true)} className="btn btn-primary">
            <Plus size={16} /> {isHousehold ? 'New shared budget' : 'New budget'}
          </button>
        )}
      </PageHeader>

      {householdMissing ? <NoHousehold /> : (
      <div className="space-y-4">
        <StaleNote answers={answers} retry={reload} />
        {summary && (summary.budget_count > 0 || Number(summary.total_spending) !== 0 || summary.spending_complete === false) && (
          <MonthTotals
            summary={summary}
            label={monthLabel(summary.month)}
            categoriesById={categoriesById}
            budgets={monthly}
            otherPeriod={new Map(rows.filter((r) => r.is_active && r.period !== 'monthly').map((r) => [r.category_id, r.period]))}
            drill={!isHousehold}
            busy={loading}
          />
        )}
        {missing.length > 0 && !loading && <LoadFailed what={missing.join(' and ')} retry={reload} />}

        {failed ? (
          <LoadFailed what="your budgets" retry={reload} />
        ) : rows.length === 0 ? (
          <div className="card empty">
            {!loaded ? 'Loading…' : (
              <>
                <PieChart size={24} className="mx-auto mb-2 text-soft" aria-hidden="true" />
                <p>
                  {!isHousehold
                    ? 'No budgets yet. Set a monthly limit for a category to see how your spending tracks against it.'
                    : canMutate
                      ? 'No shared budgets yet. Create one to start tracking household spending.'
                      : 'No shared budgets yet. Ask an owner or contributor to create one.'}
                </p>
                {canMutate && (
                  <button type="button" onClick={() => setAdding(true)} className="btn btn-primary mt-4">
                    <Plus size={16} /> {isHousehold ? 'Create the first shared budget' : 'Create your first budget'}
                  </button>
                )}
              </>
            )}
          </div>
        ) : (
          <section aria-label="Monthly budgets" aria-busy={loading} className={`card card-pad ${loading ? 'opacity-60' : ''}`}>
            <CardHeader title="By category" beside={over > 0 && <span className="badge badge-loss">{over} over budget</span>} />
            {monthly.length > 0 ? list(monthly) : (
              <p className="empty">{month ? `No monthly budgets to show for ${monthLabel(month)}.` : 'No monthly budgets.'}</p>
            )}
            {/* Each past month shows the limit that applied then (#580). */}
            {month && notShown > 0 && (
              <p className="mt-3 text-xs text-sub">
                {`${notShown} weekly, annual or paused ${notShown === 1 ? 'budget is' : 'budgets are'} only shown for the current period.`}
              </p>
            )}
          </section>
        )}

        {other.length > 0 && (
          <section aria-label="Other periods" className="card card-pad">
            <CardHeader title="Other periods" />
            <p className="mb-1 text-xs text-sub">
              Weekly and annual budgets run on their own dates, so they aren’t part of this month’s totals.
            </p>
            {list(other)}
          </section>
        )}
      </div>
      )}

      {opened && (
        <BudgetDrawer
          {...view(opened)}
          // Personal only (#571): a household budget sums members' books, which
          // have no shared transaction list.
          transactions={!isHousehold && opened.spend
            ? spendingHref({ start: opened.spend.period_start, end: opened.spend.period_end, categoryID: opened.category_id, subcategoryIDs: subcategories(opened), currency: opened.spend.currency })
            : undefined}
          onEdit={canMutate ? () => { setOpenID(null); setEditing(opened) } : undefined}
          onDelete={canMutate ? () => remove(opened.id) : undefined}
          onClose={() => setOpenID(null)}
        />
      )}
      {adding && (
        <BudgetFormModal
          mode="create"
          isHousehold={isHousehold}
          categories={categories}
          onClose={() => setAdding(false)}
          onSubmit={async (input) => {
            await create(input)
            setAdding(false)
          }}
        />
      )}
      {editing && (
        <BudgetFormModal
          mode="edit"
          isHousehold={isHousehold}
          categories={categories}
          budget={editing}
          onClose={() => setEditing(null)}
          onSubmit={async (input) => {
            await update(editing.id, input)
            setEditing(null)
          }}
        />
      )}
    </div>
  )
}
