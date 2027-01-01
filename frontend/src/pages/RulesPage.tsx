import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowDown, ArrowUp, History, Plus, Repeat2, Undo2 } from 'lucide-react'
import { getRuns, undoChange } from '../api/changes'
import { AmountDisplay } from '../components/AmountDisplay'
import { BackLink } from '../components/BackLink'
import { CategoryIcon } from '../components/CategoryIcon'
import { ConfirmDialog } from '../components/ConfirmDialog'
import { DateDisplay } from '../components/DateDisplay'
import { LoadFailed } from '../components/LoadFailed'
import { ModalShell } from '../components/ModalShell'
import { PageHeader } from '../components/PageHeader'
import { RowLink } from '../components/RowLink'
import { RuleFormModal } from '../components/RuleFormModal'
import { Toast } from '../components/transactions/Toast'
import { describeRun, formatApplyResult, formatUndone, runWords } from '../lib/ruleChanges'
import { mapByID } from '../lib/transactionRows'
import { useAccountsStore } from '../store/accountsStore'
import { useCategoriesStore } from '../store/categoriesStore'
import { useRulesStore } from '../store/rulesStore'
import type { ApplyResult, CategorizationRule, CreateRuleInput } from '../types/categorizationRule'
import type { Run } from '../types/change'

type Dialog = { kind: 'new' | 'runs' | 'reapply' } | { kind: 'edit' | 'delete'; rule: CategorizationRule }

// RulesPage lists the rules in the order they run.
export function RulesPage() {
  const { rules, loaded, error, fetch, create, update, remove, move, apply, clearError } = useRulesStore()
  const { categories, fetch: fetchCategories } = useCategoriesStore()
  const { accounts, hidden, fetch: fetchAccounts, fetchHidden } = useAccountsStore()
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const close = () => { setDialog(null); clearError() }
  const [busy, setBusy] = useState(false)
  // Runs that can be undone (#565).
  const [runs, setRuns] = useState<Run[]>([])
  const [outcome, setOutcome] = useState<{ message: string; receipt?: number } | null>(null)
  const [undoError, setUndoError] = useState<string | null>(null)

  const [runsFailed, setRunsFailed] = useState(false)
  const loadRuns = useCallback(() => getRuns().then((read) => { setRuns(read); setRunsFailed(false) }).catch(() => { setRuns([]); setRunsFailed(true) }), [])

  useEffect(() => {
    void fetch()
    void fetchCategories()
    void fetchAccounts()
    void fetchHidden()
    void loadRuns()
  }, [fetch, fetchCategories, fetchAccounts, fetchHidden, loadRuns])

  const categoryByID = useMemo(() => mapByID(categories), [categories])
  const accountByID = useMemo(() => mapByID(accounts), [accounts])

  // The store shows a failure.
  const run = async (action: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await action()
    } catch { /* shown above the list */ } finally {
      setBusy(false)
    }
  }

  const undo = async (id: number) => {
    setBusy(true)
    setUndoError(null)
    try {
      const undone = await undoChange(id)
      await loadRuns()
      setOutcome({ message: formatUndone(undone) })
      close()
    } catch {
      setUndoError('Could not undo that run. Nothing was changed; try again.')
    } finally {
      setBusy(false)
    }
  }

  const active = rules.filter((r) => r.is_active).length
  const undoFailed = undoError && <div role="alert" className="note note-error mb-4">{undoError}</div>

  return (
    <div>
      <BackLink to="/transactions" label="Transactions" />
      <PageHeader title="Rules" sub="Rules run top to bottom; the first match wins. New imports keep manual picks.">
        {runs.length > 0 && <button type="button" onClick={() => { setUndoError(null); setDialog({ kind: 'runs' }) }} className="btn"><History size={16} /> Runs</button>}
        {rules.length > 0 && <button type="button" onClick={() => setDialog({ kind: 'reapply' })} className="btn"><Repeat2 size={16} /> Re-apply</button>}
        <button type="button" onClick={() => setDialog({ kind: 'new' })} className="btn btn-primary"><Plus size={16} /> New rule</button>
      </PageHeader>

      {error && loaded && (
        <div role="alert" className="note note-error mb-4 flex items-start justify-between gap-3">
          <span>{error}</span>
          <button type="button" onClick={clearError} className="font-medium underline">Dismiss</button>
        </div>
      )}
      {dialog?.kind !== 'runs' && undoFailed}
      {runsFailed && <div className="mb-4"><LoadFailed what="the runs you can undo" retry={() => void loadRuns()} /></div>}

      <section aria-label="Match order" className="card">
        <div className="flex items-center justify-between border-b border-line px-3.5 py-3.5 md:px-5">
          <h2 className="card-title">Match order</h2>
          {rules.length > 0 && <span className="badge badge-gain">{active} enabled</span>}
        </div>
        {error && !loaded ? (
          <div className="px-3.5 pb-4 md:px-5"><LoadFailed what="your rules" retry={() => void fetch()} /></div>
        ) : rules.length === 0 ? (
          <div className="empty">
            {!loaded ? 'Loading…' : (
              <>
                <p className="font-semibold text-ink">No rules yet.</p>
                <p className="mt-1">
                  A rule categorizes matching transactions for you on every import. You can also make one from any
                  transaction’s “Create rule” action.
                </p>
                <button type="button" onClick={() => setDialog({ kind: 'new' })} className="btn btn-primary mt-4"><Plus size={16} /> Create your first rule</button>
              </>
            )}
          </div>
        ) : (
          <ol className="divide-y divide-line">
            {rules.map((r, i) => {
              const category = r.category_id == null ? undefined : categoryByID.get(r.category_id)
              const name = r.pattern || `rule ${i + 1}`
              return (
                <li key={r.id} className="relative flex items-center gap-3 px-3.5 py-3 hover:bg-canvas md:px-5">
                  <span className="relative z-1 -ml-2 flex max-sm:flex-col">
                    <button type="button" onClick={() => void run(() => move(r.id, -1))} disabled={busy || i === 0} className="icon-btn max-sm:min-h-8" aria-label={`Move "${name}" up`} title="Run earlier"><ArrowUp size={16} /></button>
                    <button type="button" onClick={() => void run(() => move(r.id, 1))} disabled={busy || i === rules.length - 1} className="icon-btn max-sm:min-h-8" aria-label={`Move "${name}" down`} title="Run later"><ArrowDown size={16} /></button>
                  </span>
                  <span className="max-sm:hidden"><CategoryIcon category={category} size={36} /></span>
                  <div className={`min-w-0 flex-1 ${r.is_active ? '' : 'opacity-60'}`}>
                    <div className="wrap-anywhere font-semibold text-ink">{r.pattern}</div>
                    <div className="text-[0.8125rem] text-sub">
                      {r.match_type} · {r.category_id == null ? 'Category unchanged' : category?.name ?? `#${r.category_id}`}
                    </div>
                    <div className="text-xs text-sub *:block">
                      {r.account_id && <span>Only in {accountByID.get(r.account_id)?.name ?? (hidden?.some((a) => a.id === r.account_id) ? 'a hidden account' : 'a deleted account')}</span>}
                      {(r.amount_min || r.amount_max) && (
                        <span><RuleAmountCondition min={r.amount_min} max={r.amount_max} currency={r.account_id ? accountByID.get(r.account_id)?.currency : undefined} /></span>
                      )}
                      {r.rename_merchant && <span>Renames to {r.rename_merchant}</span>}
                      {r.hide_matches && <span>Hides matches</span>}
                      {r.add_tags && r.add_tags.length > 0 && <span>Adds tags: {r.add_tags.join(', ')}</span>}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => void run(() => update(r.id, { is_active: !r.is_active }))}
                    disabled={busy}
                    aria-pressed={r.is_active}
                    aria-label={`"${name}" enabled`}
                    className={`btn btn-sm relative z-1 ${r.is_active ? 'btn-tint' : ''}`}
                  >
                    {r.is_active ? 'Enabled' : 'Disabled'}
                  </button>
                  <RowLink wide onOpen={() => setDialog({ kind: 'edit', rule: r })} label={`Edit "${name}"`} />
                </li>
              )
            })}
          </ol>
        )}
      </section>

      {dialog?.kind === 'new' && (
        <RuleFormModal
          mode="create"
          categories={categories}
          // A new rule comes before the existing ones.
          defaults={{ priority: Math.max(0, ...rules.map((r) => r.priority)) + 10 }}
          onClose={close}
          onSubmit={async (input) => {
            await create(input as CreateRuleInput)
            close()
          }}
        />
      )}
      {(dialog?.kind === 'edit' || dialog?.kind === 'delete') && (
        <RuleFormModal
          mode="edit"
          categories={categories}
          rule={dialog.rule}
          onClose={close}
          onDelete={() => setDialog({ kind: 'delete', rule: dialog.rule })}
          onSubmit={async (input) => {
            await update(dialog.rule.id, input)
            close()
          }}
        />
      )}
      {dialog?.kind === 'delete' && (
        <ConfirmDialog title="Delete this rule?" sub={dialog.rule.pattern} onConfirm={() => remove(dialog.rule.id)} onClose={close}>
          Transactions it already changed stay as they are.
        </ConfirmDialog>
      )}
      {dialog?.kind === 'reapply' && (
        <ReapplyDialog
          apply={(dryRun, includeManual) => apply(undefined, dryRun, includeManual)}
          onClose={close}
          onApplied={(result) => {
            close()
            setOutcome({ message: formatApplyResult(result), receipt: result.receipt_id })
            void loadRuns()
          }}
        />
      )}
      {dialog?.kind === 'runs' && (
        <ModalShell look="dialog" title="Runs" sub="The last run of each kind can be undone." dismissable onClose={close}>
          <div className="sheet-body">
            {undoFailed}
            <ul className="divide-y divide-line">
              {runs.map((r) => (
                <li key={r.id} className="flex flex-wrap items-center gap-3 py-3">
                  <div className="min-w-0 flex-1 basis-52">
                    <div className="font-medium text-ink">{describeRun(r)}</div>
                    <div className="text-xs text-sub"><DateDisplay value={r.created_at} /></div>
                  </div>
                  <button type="button" onClick={() => void undo(r.id)} disabled={busy} className="btn"><Undo2 size={16} /> {runWords[r.origin].undo}</button>
                </li>
              ))}
            </ul>
          </div>
        </ModalShell>
      )}
      {outcome && (
        <Toast
          message={outcome.message}
          busy={busy}
          onAction={outcome.receipt === undefined ? undefined : () => void undo(outcome.receipt!)}
          onDismiss={() => setOutcome(null)}
        />
      )}
    </div>
  )
}

// ReapplyDialog says what the rules would change before they run on the
// transactions that are already here.
function ReapplyDialog({ apply, onClose, onApplied }: {
  apply: (dryRun: boolean, includeManual: boolean) => Promise<ApplyResult>
  onClose: () => void
  onApplied: (result: ApplyResult) => void
}) {
  const [includeManual, setIncludeManual] = useState(true)
  const [loaded, setLoaded] = useState<ApplyResult | null>(null)
  const [loadedManual, setLoadedManual] = useState<boolean | null>(null)
  const [failedManual, setFailedManual] = useState<boolean | null>(null)
  const [busy, setBusy] = useState(false)
  const [attempt, setAttempt] = useState(0)
  // The dialog opens on the preview; its owner stays the same while it is open.
  const [check] = useState(() => apply)
  const preview = loadedManual === includeManual ? loaded : null
  const failed = failedManual === includeManual
  useEffect(() => {
    let live = true
    check(true, includeManual).then(
      (r) => { if (live) { setLoaded(r); setLoadedManual(includeManual); setFailedManual(null) } },
      () => { if (live) setFailedManual(includeManual) },
    )
    return () => { live = false }
  }, [check, attempt, includeManual])

  const start = async () => {
    setBusy(true)
    setFailedManual(null)
    try {
      onApplied(await apply(false, includeManual))
    } catch {
      setFailedManual(includeManual)
      setBusy(false)
    }
  }

  return (
    <ModalShell look="dialog" title="Re-apply rules" sub="To the transactions you already have" onClose={onClose} closeDisabled={busy}>
      <div className="sheet-body">
        <label className="mb-3 flex items-start gap-2 text-sm text-body">
          <input
            type="checkbox"
            className="mt-0.5 shrink-0"
            checked={includeManual}
            onChange={(e) => setIncludeManual(e.target.checked)}
            disabled={busy}
          />
          <span className="min-w-0">Include manually categorized transactions</span>
        </label>
        {failed && (preview
          ? <p role="alert" className="note note-error">Could not run the rules. Nothing was changed; try again.</p>
          : <LoadFailed what="what would change" retry={() => { setFailedManual(null); setAttempt((n) => n + 1) }} />)}
        {preview ? <p role="status">{formatApplyResult(preview)}</p> : !failed && <p role="status" className="text-sub">Checking what would change…</p>}
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} disabled={busy} className="btn">Cancel</button>
        <button type="button" onClick={() => void start()} disabled={busy || !preview || preview.updated === 0} className="btn btn-primary">
          {busy ? 'Applying…' : 'Apply changes'}
        </button>
      </div>
    </ModalShell>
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
