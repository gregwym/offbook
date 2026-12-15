import { isAxiosError } from 'axios'
import { useState, type ReactNode } from 'react'
import { applyRules, undoApplyRun } from '../api/categorizationRules'
import { describeRuleChanges, formatUndoResult } from '../lib/ruleChanges'
import type { ApplyResult } from '../types/categorizationRule'
import { ModalShell } from './ModalShell'
import { AmountDisplay } from './AmountDisplay'
import { CategoryEditor, Impact } from './OrganizationPreview'
import {
  applySelection, assign, destination, draftProblem, field, groupBy, number,
  proposalsFor, total, transactions, type Assignment, type CategoryDraft, type Proposal,
} from '../lib/organization'

// Steps after the analysis: new categories (only when the analysis proposes
// some), then one review list, then apply. Merchants without a saved analysis
// go to the model only when the owner presses Analyze.
const steps = ['New categories', 'Review', 'Apply']
const titles = ['Confirm new categories', 'Review transactions', 'Apply changes']
const groupCount = (n: number) => number(n) + (n === 1 ? ' group' : ' groups')

const analysisErrors = new Map([
  ['PATTERN_CHANGED', 'Transactions changed during the analysis.'],
  ['ANALYSIS_SETTINGS', 'Choose a model and turn on categorization in Settings.'],
  ['ANALYSIS_BUSY', 'Another analysis is still running.'],
  ['ANALYSIS_DENIED', 'The AI provider denied access. Check the API key in Settings.'],
  ['ANALYSIS_REJECTED', 'The AI provider rejected the request. Check the model in Settings.'],
  ['ANALYSIS_LIMITED', 'The AI provider is limiting requests. Wait a minute and try again.'],
  ['ANALYSIS_QUOTA', 'The AI provider account is out of quota.'],
  ['ANALYSIS_TIMEOUT', 'The AI provider timed out.'],
  ['ANALYSIS_TRUNCATED', 'The model hit its output limit. Try another model in Settings.'],
  ['ANALYSIS_INVALID', 'The model returned unusable suggestions.'],
  ['ANALYSIS_UNAVAILABLE', 'Could not reach the AI provider.'],
  ['ANALYSIS_SAVE', 'Could not save the analysis.'],
])
// These leave the preview out of date, so the list stays hidden until a retry.
const stale = ['PATTERN_CHANGED', 'ANALYSIS_BUSY', 'ANALYSIS_SAVE']

const changes = (r: ApplyResult) => describeRuleChanges({
  category: r.recategorized ?? 0, renamed: r.renamed ?? 0, hidden: r.hidden ?? 0,
  reviewed: r.marked_reviewed ?? 0, tagged: r.tagged ?? 0,
}, r.dry_run ? 'would' : 'did', 'organize')

const stillToReview = (n: number) =>
  n ? transactions(n) + (n === 1 ? ' still needs' : ' still need') + ' review' : 'Nothing left to review'

function GroupList({ title, groups, bulk, children }: {
  title: ReactNode
  groups: Assignment[]
  bulk?: ReactNode
  children: (g: Assignment) => ReactNode
}) {
  const [open, setOpen] = useState(false)
  if (!groups.length) return null
  return <details onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer py-3 font-medium">{title} · {transactions(total(groups))}</summary>
    {open && <>
      {bulk}
      <div className="divide-y divide-gray-200">{groups.map(children)}</div>
    </>}
  </details>
}

export function OrganizeTransactions({ onChange, accountName }: {
  onChange: () => void
  accountName: (id: number) => string | undefined
}) {
  const [result, setResult] = useState<ApplyResult>()
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState<[number, number]>()
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [picks, setPicks] = useState<Record<string, boolean>>({})
  const [step, setStep] = useState(0)
  const [drafts, setDrafts] = useState<Record<string, CategoryDraft>>({})
  const [choices, setChoices] = useState<Record<string, string>>({})
  const groups = result?.groups ?? []
  const options = result?.options ?? []
  const proposals = proposalsFor(groups, options, drafts)
  const problem = draftProblem(proposals, options)
  const rows = groups.map(g => assign(g, proposals, options))
  const assigned = groups.map((g, i) => choices[g.key] ? assign(g, proposals, options, choices[g.key]) : rows[i])
  const byKey = new Map(assigned.map(g => [g.key, g]))
  const picked = (g: Assignment) => picks[g.key] ?? byKey.get(g.key)!.ready
  const selected = assigned.filter(g => !g.blocked && picked(g))
  const count = total(selected)
  const left = result?.inbox && result.inbox.total - selected.reduce((n, g) => n + (g.unreviewed ?? 0), 0)
  const first = proposals.length ? 1 : groups.length ? 2 : 3
  const current = Math.max(step, first)

  function changeDraft(proposal: Proposal, draft: CategoryDraft) {
    const affected = new Set(proposal.groups.map(g => g.key))
    for (const [key, target] of Object.entries(choices)) {
      if (target === proposal.key) affected.add(key)
    }
    setDrafts({ ...drafts, [proposal.key]: draft })
    setChoices(Object.fromEntries(Object.entries(choices).filter(([key]) => !affected.has(key))))
    const next = { ...picks }
    for (const key of affected) {
      if (choices[key] || draft.mode === 'decline') next[key] = false
    }
    setPicks(next)
  }

  // Runs every analysis the preview still needs, one batch at a time, and
  // refreshes the list after each saved batch.
  async function analyze(preview: ApplyResult) {
    let key = preview.analysis_key
    let remaining = preview.pending_patterns ?? 0
    const all = remaining
    try {
      while (remaining > 0) {
        setProgress([all - remaining, all])
        const next = await applyRules('organize', true, { analyze: true, analysis_key: key })
        const pending = next.pending_patterns ?? 0
        if (!next.dry_run || pending >= remaining || (!next.calls && pending)) {
          setResult(undefined)
          setError('Analysis stopped. ' + groupCount(remaining) + ' not analyzed.')
          return
        }
        remaining = pending
        key = next.analysis_key
        showResult(next)
      }
    } catch (err) {
      const data = isAxiosError<{ code?: string, pending_patterns?: number, data?: ApplyResult }>(err) ? err.response?.data : undefined
      const code = data?.code ?? ''
      const partial = data?.data
      if (code === 'ANALYSIS_INVALID' && partial?.dry_run) {
        showResult(partial)
        remaining = partial.pending_patterns ?? remaining
      } else if (!analysisErrors.has(code) || stale.includes(code)) {
        setResult(undefined)
      }
      setError((analysisErrors.get(code) ?? 'Analysis stopped.') + ' ' +
        groupCount(data?.pending_patterns ?? remaining) + ' not analyzed.')
    } finally {
      setProgress(undefined)
    }
  }

  function showResult(next: ApplyResult) {
    next.groups?.sort((a, b) => Number(!!b.create) - Number(!!a.create) || Number(b.changes_category) - Number(a.changes_category) || b.count - a.count)
    setResult(next)
  }

  async function start(preview: ApplyResult) {
    setBusy(true)
    setError('')
    try {
      await analyze(preview)
    } finally {
      setBusy(false)
    }
  }

  function close() {
    setMessage('')
    setError('')
    setResult(undefined)
  }

  async function run(action: 'preview' | 'apply' | 'undo') {
    setBusy(true)
    setError('')
    setMessage('')
    try {
      if (action === 'undo') {
        if (!result?.run_id) return
        const undo = await undoApplyRun(result.run_id)
        setMessage(formatUndoResult(undo) + (undo.retained_categories ? ' Categories still in use were kept.' : ''))
        setResult(undefined)
        onChange()
        return
      }
      if (action === 'preview') {
        const next = await applyRules('organize', true)
        showResult(next)
        setStep(0)
        setDrafts({})
        setChoices({})
        setPicks({})
        return
      }
      const next = await applyRules('organize', false, groups.length ? applySelection(selected) : undefined)
      setResult(next)
      setMessage((changes(next) || 'Nothing changed') + '.' + (left === undefined ? '' : ' ' + stillToReview(left) + '.'))
      onChange()
    } catch {
      setError(action === 'undo' ? 'Could not undo. Check the latest run in Rules.' : 'Could not finish organizing.')
      setResult(undefined)
      if (action !== 'preview') onChange()
    } finally {
      setBusy(false)
    }
  }

  function groupRow(original: Assignment) {
    const g = byKey.get(original.key)!
    const label = [g.merchant, g.purpose].filter(Boolean).join(' · ') + ' · ' + number(g.count) + (g.direction === 'debit' ? ' out' : ' in')
    const keepLabel = 'Keep ' + g.from
    const evidence = g.evidence?.replaceAll('_', ' ').toLowerCase()
    return <div key={g.key} className="space-y-2 py-3">
      <label className="flex min-h-10 items-center gap-2 font-medium">
        {!g.blocked && <input type="checkbox" disabled={busy}
          checked={picked(g)} onChange={e => setPicks({ ...picks, [g.key]: e.target.checked })} />}
        {label}
      </label>
      {g.review && !original.ready && (g.can_keep || !g.no_suggestion) && <p className="text-xs text-amber-800">{g.reason}</p>}
      {g.review && <select aria-label={'Category for ' + g.merchant} disabled={busy}
        className={field} value={choices[g.key] ?? ''}
        onChange={e => {
          setChoices({ ...choices, [g.key]: e.target.value })
          setPicks({ ...picks, [g.key]: true })
        }}>
        <option value="">{original.reviewOnly ? keepLabel : original.blocked ? 'Choose a category…' : (original.creation ? 'Create ' : '') + original.to}</option>
        {proposals.filter(p => p.draft.mode === 'create' && !p.groups.some(row => row.key === g.key)).map(p =>
          <option key={p.key} value={p.key}>Create {destination(p.draft, options)}</option>)}
        {g.can_keep && !original.reviewOnly && <option value={g.from_id}>{keepLabel}</option>}
        {options.filter(o => !g.can_keep || o.id !== g.from_id).map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
      </select>}
      {!g.blocked && <p>{g.to === g.from ? g.from + ' unchanged' : g.from + ' → ' + g.to}</p>}
      <details className="text-xs">
        <summary className="cursor-pointer py-2 text-indigo-700">Details</summary>
        <p>{accountName(g.account_id)} · {g.source === 'plaid' ? 'Plaid' : g.source} · Latest {g.sample}</p>
        {(!g.review || (g.no_suggestion && !g.can_keep)) && <p>{g.reason}</p>}
        {evidence && <p>Bank category · {evidence}</p>}
        <p>Total · <AmountDisplay amount={g.amount} currency={g.symbol} /></p>
        {g.budget_to !== g.budget_from && <p>Budget · {g.budget_from} → {g.budget_to}</p>}
        {g.changes_tags && <p>Automatic tags change.</p>}
      </details>
    </div>
  }

  const decide = rows.filter(g => !g.ready)
  const prepared = rows.filter(g => g.ready)
  const applyLabel = groups.length ? 'Apply to ' + transactions(count) : 'Apply'
  const nextLabel = current === 2 && !count ? 'Nothing selected' : current === 3 ? applyLabel : 'Continue'
  const shown = steps.map((title, n) => [title, n + 1] as const).filter(([, n]) => n >= first)
  const preview = result?.dry_run && !progress ? result : undefined
  const ask = preview?.model && preview.pending_patterns && !error ? preview : undefined
  const work = !!preview && !ask && (groups.length > 0 || preview.updated > 0)

  return <>
    <button type="button" disabled={busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={() => void run('preview')}>
      {busy && !result ? 'Checking…' : 'Organize transactions'}
    </button>
    {(result || message || error || progress) && <ModalShell size="2xl" fullscreen aria-label="Organize transactions">
      <header className="shrink-0 border-b border-gray-200 px-5 pb-3 pt-2">
        <div className="flex items-center justify-between gap-2">
          <h2 className="font-semibold">Organize transactions</h2>
          <button type="button" disabled={busy} className="min-h-11 text-sm text-indigo-700" onClick={close}>Close</button>
        </div>
        {work && shown.length > 1 && <ol className="flex gap-1.5 text-xs font-medium">
          {shown.map(([title, n], i) => <li key={title} aria-current={current === n ? 'step' : undefined}
            className={'grow border-t-4 pt-1 ' + (current >= n ? 'border-indigo-600 text-indigo-700' : 'border-gray-200 text-gray-500')}>
            {current > n ? '✓' : i + 1} {title}
          </li>)}
        </ol>}
      </header>
      <div key={work ? current : 'status'} className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-5 text-sm text-gray-700">
        {progress && <div role="status" className="space-y-3 pt-8 text-center">
          <h3 className="text-xl font-semibold text-gray-900">Analyzing transactions</h3>
          <div role="progressbar" aria-label="Analysis progress" aria-valuemin={0} aria-valuemax={progress[1]} aria-valuenow={progress[0]} className="h-2 overflow-hidden rounded-full bg-gray-200">
            <div className="h-full rounded-full bg-indigo-600 transition-all" style={{ width: `${Math.max(5, progress[0] / Math.max(1, progress[1]) * 100)}%` }} />
          </div>
        </div>}
        {!progress && error && <div role="alert" className="space-y-2 rounded-xl bg-amber-50 p-4 text-amber-900">
          <p>{error}</p>
          <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void run('preview')}>Try again</button>
        </div>}
        {!progress && !result?.dry_run && <>
          {message && <p role="status">{message}</p>}
          {result?.run_id && <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void run('undo')}>Undo</button>}
        </>}
        {ask && <>
          <h3 className="text-xl font-semibold text-gray-900">Analyze new merchants</h3>
          <p>Get category suggestions from {ask.model} for {groupCount(ask.pending_patterns!)} of new merchants.</p>
        </>}
        {preview && !ask && !work && <p role="status">Nothing to organize.</p>}
        {work && <h3 className="text-xl font-semibold text-gray-900">{titles[current - 1]}</h3>}
        {work && current === 1 && proposals.map(p =>
          <CategoryEditor key={p.key} proposal={p} options={options} onChange={draft => changeDraft(p, draft)} />)}
        {work && current === 2 && <>
          {decide.length > 0 && <section className="space-y-1">
            <h4 className="font-semibold text-gray-900">Needs your choice · {transactions(total(decide))}</h4>
            <div className="divide-y divide-gray-200 border-y border-gray-200">{decide.map(groupRow)}</div>
          </section>}
          {prepared.length > 0 && <section className="space-y-1">
            <h4 className="font-semibold text-gray-900">Ready · {transactions(total(prepared))}</h4>
            <div className="divide-y divide-gray-200 border-y border-gray-200">
              {groupBy(prepared, g => byKey.get(g.key)!.to).map(([target, matches]) =>
                <GroupList key={target} title={target} groups={matches}
                  bulk={<label className="flex min-h-11 items-center gap-2 font-medium">
                    <input type="checkbox" checked={matches.every(picked)} onChange={e => {
                      const updated = { ...picks }
                      for (const g of matches) updated[g.key] = e.target.checked
                      setPicks(updated)
                    }} />Select all for {target}
                  </label>}>{groupRow}</GroupList>)}
            </div>
          </section>}
        </>}
        {work && current === 3 && (groups.length ? <Impact groups={selected} left={left} /> : <p>{changes(preview)}</p>)}
      </div>
      {ask && <footer className="shrink-0 border-t border-gray-200 p-4 text-sm">
        <button type="button" disabled={busy} onClick={() => void start(ask)}
          className="ml-auto block min-h-11 rounded-lg bg-indigo-600 px-4 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600">Analyze</button>
      </footer>}
      {work && <footer className="shrink-0 border-t border-gray-200 p-4 text-sm">
        {current === 1 && problem && <p role="alert" className="mb-2 text-red-700">{problem}</p>}
        <div className="flex items-center justify-between gap-2">
          {current > first && <button type="button" disabled={busy} className="min-h-11 px-2 text-indigo-700"
            onClick={() => setStep(current - 1)}>Back</button>}
          <button key={current} type="button"
            disabled={busy || current === 1 && !!problem || current === 2 && !count}
            className="ml-auto min-h-11 rounded-lg bg-indigo-600 px-4 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600"
            onClick={() => current === 3 ? void run('apply') : setStep(current + 1)}>{nextLabel}</button>
        </div>
      </footer>}
    </ModalShell>}
  </>
}
