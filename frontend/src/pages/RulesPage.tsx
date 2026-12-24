import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowDown, ArrowUp, Pencil, Plus, RefreshCw, Trash2, Undo2 } from 'lucide-react'
import { AmountDisplay } from '../components/AmountDisplay'
import { RuleFormModal } from '../components/RuleFormModal'
import { getRuns, undoChange } from '../api/changes'
import { describeRun, formatApplyResult, formatUndone, runWords } from '../lib/ruleChanges'
import { useAccountsStore } from '../store/accountsStore'
import { useCategoriesStore } from '../store/categoriesStore'
import { useRulesStore } from '../store/rulesStore'
import type { Category } from '../types/category'
import type { Run } from '../types/change'
import type {
  CategorizationRule,
  CreateRuleInput,
} from '../types/categorizationRule'

export function RulesPage() {
  const { rules, loading, error, fetch, create, update, remove, move, apply, clearError } = useRulesStore()
  const { categories, fetch: fetchCategories } = useCategoriesStore()
  const { accounts, fetch: fetchAccounts } = useAccountsStore()
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<CategorizationRule | null>(null)
  const [applying, setApplying] = useState(false)
  const [moving, setMoving] = useState(false)
  const [applyMsg, setApplyMsg] = useState<string | null>(null)
  const [previewed, setPreviewed] = useState(false)
  // Runs that can be undone (#565).
  const [runs, setRuns] = useState<Run[]>([])
  const [undoing, setUndoing] = useState<number>()
  const [undoError, setUndoError] = useState<string | null>(null)

  // Best-effort: without it the page just doesn't offer Undo.
  const loadRuns = useCallback(() => getRuns().then(setRuns).catch(() => setRuns([])), [])

  useEffect(() => {
    void fetch()
    void fetchCategories()
    void fetchAccounts()
    void loadRuns()
  }, [fetch, fetchCategories, fetchAccounts, loadRuns])

  const categoriesById = useMemo(() => {
    const m = new Map<number, Category>()
    for (const c of categories) m.set(c.id, c)
    return m
  }, [categories])

  const accountsById = useMemo(() => new Map(accounts.map((a) => [a.id, a])), [accounts])

  // Next priority = (max existing) + 10, or 10 if no rules yet. Matches the
  // backend's tie-break (priority DESC, id ASC) — new rules outrank old ones
  // by default but the user can edit.
  const nextPriority = useMemo(() => {
    if (rules.length === 0) return 10
    return rules.reduce((m, r) => Math.max(m, r.priority), 0) + 10
  }, [rules])

  const runMove = async (id: number, offset: -1 | 1) => {
    setMoving(true)
    try {
      await move(id, offset)
    } finally {
      setMoving(false)
    }
  }

  const runApply = async (dryRun = false) => {
    setApplying(true)
    setApplyMsg(null)
    setPreviewed(false)
    try {
      const result = await apply(undefined, dryRun)
      setApplyMsg(formatApplyResult(result))
      setPreviewed(dryRun)
      if (result.receipt_id) {
        setUndoError(null)
        await loadRuns()
      }
    } catch {
      // store already captured the error; toast it via the error banner
    } finally {
      setApplying(false)
    }
  }

  const runUndo = async (id: number) => {
    setUndoing(id)
    setUndoError(null)
    try {
      const undone = await undoChange(id)
      await loadRuns()
      setApplyMsg(formatUndone(undone))
      setPreviewed(false)
    } catch {
      setUndoError('Could not undo that run. Nothing was changed; try again.')
    } finally {
      setUndoing(undefined)
    }
  }

  return (
    <div>
      {/* Three actions don't fit beside the long subtitle without stacking
          into a column (#630), so they sit in a row under it at every width. */}
      <div className="flex flex-col gap-3">
        <div>
          <h1 className="text-2xl font-semibold text-ink">Rules</h1>
          <p className="mt-1 text-sm text-sub">
            Rules run top to bottom; the first match wins. Manual picks always win.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {/* Bulk actions only mean something once a rule exists (#627). */}
          {rules.length > 0 && (
            <>
              <button
                type="button"
                onClick={() => runApply(true)}
                disabled={applying || rules.length === 0}
                className="btn shrink-0"
              >
                Preview changes
              </button>
              <button
                type="button"
                onClick={() => runApply(false)}
                disabled={applying || rules.length === 0}
                className="btn shrink-0"
              >
                <RefreshCw size={16} className={applying ? 'animate-spin' : ''} />
                {applying ? 'Applying…' : 'Re-apply to all transactions'}
              </button>
            </>
          )}
          <button
            type="button"
            onClick={() => setAdding(true)}
            className="btn btn-primary shrink-0"
          >
            <Plus size={16} /> New rule
          </button>
        </div>
      </div>

      {error && (
        <div className="note note-error mt-4 flex items-start justify-between">
          <span>{error}</span>
          <button type="button" onClick={clearError} className="ml-3 text-loss hover:text-loss">×</button>
        </div>
      )}
      {applyMsg && (
        <div className="note note-ok mt-4 flex items-start justify-between">
          <span>
            {applyMsg}
            {previewed && (
              <button
                type="button"
                onClick={() => runApply(false)}
                disabled={applying}
                className="ml-3 font-medium underline hover:text-gain disabled:opacity-50"
              >
                Apply now
              </button>
            )}
          </span>
          <button type="button" aria-label="Dismiss" onClick={() => { setApplyMsg(null); setPreviewed(false) }} className="ml-3 text-gain hover:text-gain">×</button>
        </div>
      )}
      {undoError && (
        <div role="alert" className="note note-error mt-4 flex items-start justify-between">
          <span>{undoError}</span>
          <button type="button" aria-label="Dismiss" onClick={() => setUndoError(null)} className="ml-3 text-loss hover:text-loss">×</button>
        </div>
      )}
      {runs.map(run => (
        <div key={run.id} className="note mt-4 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
          <span>
            {describeRun(run)}
          </span>
          <button
            type="button"
            onClick={() => runUndo(run.id)}
            disabled={undoing !== undefined || applying}
            className="btn shrink-0 self-start sm:self-auto"
          >
            <Undo2 size={16} />
            {undoing === run.id ? 'Undoing…' : runWords[run.origin].undo}
          </button>
        </div>
      ))}

      <div className="card table-scroll mt-6">
        <table className="min-w-full divide-y divide-line text-sm">
          <thead className="table-head">
            <tr>
              <th className="px-2 py-2 text-left sm:px-4">
                <span aria-hidden="true">#</span>
                <span className="sr-only">Run order</span>
              </th>
              <th className="px-2 py-2 sm:px-4 text-left">Pattern</th>
              <th className="hidden px-4 py-2 text-left sm:table-cell">Match</th>
              <th className="px-2 py-2 sm:px-4 text-left">Category</th>
              <th className="hidden px-4 py-2 text-center sm:table-cell">Active</th>
              <th className="px-2 py-2 sm:px-4"></th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {loading && rules.length === 0 && (
              <tr><td colSpan={6} className="px-4 py-6 text-center text-soft">Loading…</td></tr>
            )}
            {!loading && rules.length === 0 && (
              <tr><td colSpan={6} className="px-4 py-8 text-center">
                <div className="text-body">No rules yet.</div>
                <div className="mt-1 text-sm text-sub">
                  A rule categorizes matching transactions for you on every import. You can also make one from any
                  transaction’s “Create rule” action.
                </div>
                <button
                  type="button"
                  onClick={() => setAdding(true)}
                  className="btn btn-primary mt-3"
                >
                  <Plus size={16} /> Create your first rule
                </button>
              </td></tr>
            )}
            {rules.map((r, i) => (
              <tr key={r.id} className="hover:bg-muted">
                <td className="px-2 py-2 font-mono text-body sm:px-4">{i + 1}</td>
                <td className="px-2 py-2 sm:px-4 font-mono text-ink">
                  {r.pattern}
                  {!r.is_active && <span className="ml-2 text-xs text-soft sm:hidden">(inactive)</span>}
                  {r.account_id && (
                    <span className="block font-sans text-xs text-sub">
                      Only in {accountsById.get(r.account_id)?.name ?? 'a deleted account'}
                    </span>
                  )}
                  {(r.amount_min || r.amount_max) && (
                    <span className="block font-sans text-xs text-sub">
                      <RuleAmountCondition
                        min={r.amount_min}
                        max={r.amount_max}
                        currency={r.account_id ? accountsById.get(r.account_id)?.currency : undefined}
                      />
                    </span>
                  )}
                  {r.rename_merchant && (
                    <span className="block font-sans text-xs text-sub">Renames to {r.rename_merchant}</span>
                  )}
                  {r.hide_matches && (
                    <span className="block font-sans text-xs text-sub">Hides matches</span>
                  )}
                  {r.add_tags && r.add_tags.length > 0 && (
                    <span className="block font-sans text-xs text-sub">Adds tags: {r.add_tags.join(', ')}</span>
                  )}
                </td>
                <td className="hidden px-4 py-2 text-body sm:table-cell">{r.match_type}</td>
                <td className="px-2 py-2 text-body sm:px-4">
                  {r.category_id == null ? (
                    <span className="text-sub">Category unchanged</span>
                  ) : (
                    (categoriesById.get(r.category_id)?.name ?? `#${r.category_id}`)
                  )}
                </td>
                <td className="hidden px-4 py-2 text-center sm:table-cell">
                  <span className={r.is_active ? 'text-gain' : 'text-soft'}>
                    {r.is_active ? 'yes' : 'no'}
                  </span>
                </td>
                <td className="whitespace-nowrap px-2 py-2 text-right sm:px-4">
                  <button
                    type="button"
                    onClick={() => runMove(r.id, -1)}
                    disabled={moving || i === 0}
                    className="icon-btn"
                    aria-label={`Move "${r.pattern || `rule ${i + 1}`}" up`}
                    title="Run earlier"
                  >
                    <ArrowUp size={16} />
                  </button>
                  <button
                    type="button"
                    onClick={() => runMove(r.id, 1)}
                    disabled={moving || i === rules.length - 1}
                    className="icon-btn sm:mr-1"
                    aria-label={`Move "${r.pattern || `rule ${i + 1}`}" down`}
                    title="Run later"
                  >
                    <ArrowDown size={16} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setEditing(r)}
                    className="icon-btn"
                    aria-label="Edit"
                  >
                    <Pencil size={16} />
                  </button>
                  <button
                    type="button"
                    onClick={async () => {
                      if (window.confirm(`Delete rule "${r.pattern}"?`)) {
                        await remove(r.id)
                      }
                    }}
                    className="icon-btn hover:text-loss"
                    aria-label="Delete"
                  >
                    <Trash2 size={16} />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {adding && (
        <RuleFormModal
          mode="create"
          categories={categories}
          defaults={{ priority: nextPriority }}
          onClose={() => setAdding(false)}
          onSubmit={async (input) => {
            await create(input as CreateRuleInput)
            setAdding(false)
          }}
        />
      )}

      {editing && (
        <RuleFormModal
          mode="edit"
          categories={categories}
          rule={editing}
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

// States a rule's amount condition (#550) in words; amounts ignore the sign.
function RuleAmountCondition({ min, max, currency }: { min?: string | null; max?: string | null; currency?: string }) {
  if (min && max) {
    return <>Amount <AmountDisplay amount={min} currency={currency} /> to <AmountDisplay amount={max} currency={currency} /></>
  }
  if (min) return <>Amount <AmountDisplay amount={min} currency={currency} /> or more</>
  return <>Amount up to <AmountDisplay amount={max} currency={currency} /></>
}
