import { useEffect, useMemo, useState } from 'react'
import { Plus, Target } from 'lucide-react'
import { MonthStepper } from '../components/MonthStepper'
import { monthLabel } from '../lib/month'
import { type BudgetRow, useScopedBudgets } from '../hooks/useScopedBudgets'
import { useCategoriesStore } from '../store/categoriesStore'
import type { Category } from '../types/category'
import { spendingHref } from '../lib/spendingLink'
import { errMsg } from '../lib/errors'
import { MonthTotals } from '../components/budgets/MonthTotals'
import { BudgetCard } from '../components/budgets/BudgetCard'
import { BudgetFormModal } from '../components/budgets/BudgetFormModal'

export function BudgetsPage() {
  const {
    scope,
    month,
    setMonth,
    rows,
    summary,
    summaryFailed,
    loading,
    error,
    canMutate,
    householdMissing,
    create,
    update,
    remove,
    reload,
    clearError,
  } = useScopedBudgets()
  const { categories, fetch: fetchCategories } = useCategoriesStore()
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<BudgetRow | null>(null)
  const [rowError, setRowError] = useState<string | null>(null)

  useEffect(() => {
    void fetchCategories()
  }, [fetchCategories])

  const categoriesById = useMemo(() => {
    const m = new Map<number, Category>()
    for (const c of categories) m.set(c.id, c)
    return m
  }, [categories])

  if (householdMissing) {
    return (
      <div className="rounded-lg border border-gray-200 bg-surface p-8 text-center">
        <Target size={28} className="mx-auto text-gray-300 mb-2" />
        <h1 className="text-base font-medium text-gray-900">No household yet</h1>
        <p className="text-sm text-gray-500 mt-1">
          Use the scope switcher in the sidebar to create or join a household.
        </p>
      </div>
    )
  }

  const isHousehold = scope === 'household'
  // A past month (#577) shows active monthly budgets only: a weekly or annual
  // period doesn't line up with a calendar month, and a paused budget has no
  // spend to show.
  const shown = month ? rows.filter((r) => r.period === 'monthly' && r.is_active) : rows
  const notShown = rows.length - shown.length
  // This month (#589): weekly and annual budgets run on their own dates, so
  // they sit apart from the month's cards and totals.
  const monthCards = shown.filter((r) => r.period === 'monthly')
  const otherCards = shown.filter((r) => r.period !== 'monthly')
  const renderCard = (b: BudgetRow) => {
    const subcategoryIDs = b.spend?.category_ids.filter((id) => id !== b.category_id) ?? []
    return (
      <BudgetCard
        key={b.id}
        row={b}
        currency={b.spend?.currency ?? summary?.currency ?? ''}
        category={categoriesById.get(b.category_id)}
        includes={subcategoryIDs.map((id) => categoriesById.get(id)?.name ?? `#${id}`)}
        canMutate={canMutate}
        drillHref={
          // Personal only (#571): a household budget sums members'
          // books, which have no shared transaction list.
          !isHousehold && b.spend
            ? spendingHref({ start: b.spend.period_start, end: b.spend.period_end, categoryID: b.category_id, subcategoryIDs })
            : undefined
        }
        onEdit={() => setEditing(b)}
        onDelete={async () => {
          if (!window.confirm('Delete this budget?')) return
          try {
            await remove(b.id)
          } catch (e) {
            setRowError(errMsg(e))
          }
        }}
      />
    )
  }

  return (
    <div>
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold text-gray-900">
            {isHousehold ? 'Shared budgets' : 'Budgets'}
          </h1>
        </div>
        {canMutate && (
          <button
            type="button"
            onClick={() => setAdding(true)}
            className="inline-flex shrink-0 items-center gap-2 whitespace-nowrap rounded-md bg-indigo-600 px-3 py-2 text-sm font-medium text-white hover:bg-indigo-700"
          >
            <Plus size={16} /> {isHousehold ? 'New shared budget' : 'New budget'}
          </button>
        )}
      </div>

      {(rows.length > 0 || month) && (
        <MonthStepper month={month} onChange={setMonth} label="Budget month" />
      )}
      {/* Each past month shows the limit that applied then (#580). */}
      {month && rows.length > 0 && notShown > 0 && (
        <p className="mt-2 text-xs text-gray-500">
          {`${notShown} weekly, annual or paused ${notShown === 1 ? 'budget is' : 'budgets are'} only shown for the current period.`}
        </p>
      )}

      {summary && (summary.budget_count > 0 || Number(summary.total_spending) !== 0 || summary.spending_complete === false) && (
        <MonthTotals
          summary={summary}
          label={monthLabel(summary.month)}
          categoriesById={categoriesById}
          otherPeriod={new Map(rows.filter((r) => r.is_active && r.period !== 'monthly').map((r) => [r.category_id, r.period]))}
          drill={!isHousehold}
          busy={loading}
        />
      )}
      {summaryFailed && !loading && (
        <p className="mt-4 text-sm text-gray-500">
          The month’s totals didn’t load.{' '}
          <button type="button" onClick={() => void reload()} className="font-medium text-indigo-600 hover:text-indigo-800">
            Try again
          </button>
        </p>
      )}

      {(error || rowError) && (
        <div className="mt-4 flex items-start justify-between rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          <span>{error ?? rowError}</span>
          <button
            type="button"
            onClick={() => {
              clearError()
              setRowError(null)
            }}
            className="ml-3 text-red-600 hover:text-red-800"
          >
            ×
          </button>
        </div>
      )}

      <div
        aria-busy={loading}
        className={['mt-6 grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3', loading && rows.length > 0 ? 'opacity-60' : ''].join(' ')}
      >
        {loading && rows.length === 0 && (
          <div className="rounded-lg border border-gray-200 bg-surface px-4 py-6 text-center text-gray-400">Loading…</div>
        )}
        {!loading && month && rows.length > 0 && shown.length === 0 && (
          <div className="rounded-lg border border-dashed border-gray-300 bg-surface px-4 py-6 text-center text-gray-500">
            No monthly budgets to show for {monthLabel(month)}.
          </div>
        )}
        {!loading && rows.length === 0 && (
          <div className="rounded-lg border border-dashed border-gray-300 bg-surface px-4 py-6 text-center text-gray-500">
            <Target size={24} className="mx-auto mb-1 text-gray-300" />
            {isHousehold
              ? canMutate
                ? 'No shared budgets yet — create one to start tracking household spending.'
                : 'No shared budgets yet. Ask an owner or contributor to create one.'
              : 'No budgets yet — set a monthly limit for a category to see how your spending tracks against it.'}
            {canMutate && (
              <div>
                <button
                  type="button"
                  onClick={() => setAdding(true)}
                  className="mt-3 inline-flex min-h-9 items-center gap-2 rounded-md bg-indigo-600 px-3 py-2 text-sm font-medium text-white hover:bg-indigo-700"
                >
                  <Plus size={16} /> {isHousehold ? 'Create the first shared budget' : 'Create your first budget'}
                </button>
              </div>
            )}
          </div>
        )}
        {monthCards.map(renderCard)}
      </div>

      {otherCards.length > 0 && (
        <section aria-labelledby="other-periods" className="mt-8">
          <h2 id="other-periods" className="text-sm font-semibold text-gray-900">Other periods</h2>
          <p className="mt-0.5 text-xs text-gray-500">
            Weekly and annual budgets run on their own dates, so they aren’t part of this month’s totals.
          </p>
          <div className="mt-3 grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {otherCards.map(renderCard)}
          </div>
        </section>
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
