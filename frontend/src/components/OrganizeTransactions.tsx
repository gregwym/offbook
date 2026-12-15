import { isAxiosError } from 'axios'
import { useState, type ReactNode } from 'react'
import { applyRules, undoApplyRun } from '../api/categorizationRules'
import { formatApplyResult, formatUndoResult } from '../lib/ruleChanges'
import type { ApplyResult } from '../types/categorizationRule'
import { ModalShell } from './ModalShell'
import { AmountDisplay } from './AmountDisplay'
import { CategoryEditor, Impact, ReviewScope, Selection } from './OrganizationPreview'
import {
  applySelection, assign, destination, draftProblem, field, groupBy, number,
  proposalsFor, total, transactions, type Assignment, type CategoryDraft, type Proposal,
} from '../lib/organization'

type Decision = 'apply' | 'skip' | 'later'
const steps = ['Analysis', 'Categories', 'Assign', 'Preview']
const groupCount = (n: number) => number(n) + (n === 1 ? ' group' : ' groups')
const progress = (saved: number, remaining: number) =>
  groupCount(saved) + ' saved this run · ' + groupCount(remaining) + ' remaining'

const analysisErrors = new Map([
  ['PATTERN_CHANGED', 'The preview is out of date. Close and reopen Organize transactions.'],
  ['ANALYSIS_SETTINGS', 'Confirm your model and enable categorization in Settings.'],
  ['ANALYSIS_BUSY', 'Analysis is already running. Reopen the preview when it finishes.'],
  ['ANALYSIS_DENIED', 'The provider denied access. Check the API token and model permissions in Settings.'],
  ['ANALYSIS_REJECTED', 'The provider rejected the request. Check the model and endpoint in Settings.'],
  ['ANALYSIS_LIMITED', 'The provider is limiting requests. Wait before trying again.'],
  ['ANALYSIS_QUOTA', 'The provider reported insufficient quota. Check your API billing and limits.'],
  ['ANALYSIS_TIMEOUT', 'The provider timed out. Check usage before trying again.'],
  ['ANALYSIS_TRUNCATED', 'The model reached its output limit. Check usage and consider another model in Settings.'],
  ['ANALYSIS_INVALID', 'The model returned an unusable result. No automatic retry. Check API usage before trying again.'],
  ['ANALYSIS_UNAVAILABLE', 'Could not complete the provider request. Check service availability and usage before retrying.'],
  ['ANALYSIS_SAVE', 'Could not save the full batch. Reopen the preview before retrying.'],
])

function GroupList({ title, groups, hint, bulk, children }: {
  title: ReactNode
  groups: Assignment[]
  hint?: string
  bulk?: ReactNode
  children: (g: Assignment) => ReactNode
}) {
  const [open, setOpen] = useState(false)
  if (!groups.length) return null
  return <details onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer py-3 font-medium">{title} · {transactions(total(groups))}</summary>
    {open && <>
      {hint && <p className="pb-2 text-xs">{hint}</p>}
      {bulk}
      <div className="divide-y divide-gray-200">{groups.map(children)}</div>
    </>}
  </details>
}

export function OrganizeTransactions({ onChange, accountName, onTransfers }: {
  onTransfers?: () => void
  onChange: () => void
  accountName: (id: number) => string | undefined
}) {
  const [result, setResult] = useState<ApplyResult>()
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [decisions, setDecisions] = useState<Record<string, Decision>>({})
  const [step, setStep] = useState(1)
  const [drafts, setDrafts] = useState<Record<string, CategoryDraft>>({})
  const [choices, setChoices] = useState<Record<string, string>>({})
  const [includeReady, setIncludeReady] = useState(true)
  const groups = result?.groups ?? []
  const options = result?.options ?? []
  const proposals = proposalsFor(groups, options, drafts)
  const problem = draftProblem(proposals, options)
  const rows = groups.map(g => assign(g, proposals, options))
  const assigned = groups.map((g, i) => choices[g.key] ? assign(g, proposals, options, choices[g.key]) : rows[i])
  const byKey = new Map(assigned.map(g => [g.key, g]))
  const ready = assigned.filter(g => g.ready)
  const declined = rows.filter(g => g.create && g.blocked)
  const ambiguous = rows.filter(g => !g.ready && !g.no_suggestion && !(g.create && g.blocked))
  const decision = (g: Assignment) => decisions[g.key] ?? (includeReady && byKey.get(g.key)!.ready ? 'apply' : 'later')
  const selected = assigned.filter(g => !g.blocked && decision(g) === 'apply')
  const skipped = rows.filter(g => decision(g) === 'skip')
  const skip = skipped.map(g => g.key)
  const count = total(selected)
  const hasSelection = count > 0 || skip.length > 0
  const skipLabel = 'Skip ' + transactions(total(skipped))

  function changeDraft(proposal: Proposal, draft: CategoryDraft) {
    const affected = new Set(proposal.groups.map(g => g.key))
    for (const [key, target] of Object.entries(choices)) {
      if (target === proposal.key) affected.add(key)
    }
    setDrafts({ ...drafts, [proposal.key]: draft })
    setChoices(Object.fromEntries(Object.entries(choices).filter(([key]) => !affected.has(key))))
    const next = { ...decisions }
    for (const key of affected) {
      if (choices[key] || draft.mode === 'decline') next[key] = 'later'
    }
    setDecisions(next)
  }

  function toggleReady(include: boolean) {
    setIncludeReady(include)
    setDecisions(include ? Object.fromEntries(Object.entries(decisions).filter(([k]) => !ready.some(g => g.key === k))) : {})
  }

  async function analyze(preview: ApplyResult) {
    let key = preview.analysis_key
    let saved = 0
    let remaining = preview.pending_patterns ?? 0
    try {
      while (remaining > 0) {
        setMessage('Analyzing history · ' + progress(saved, remaining))
        const next = await applyRules('organize', true, { analyze: true, analysis_key: key })
        const pending = next.pending_patterns ?? 0
        if (!next.dry_run || pending >= remaining || (!next.calls && pending)) {
          setResult(undefined)
          setMessage('')
          setError('Analysis stopped without confirmed progress. Reopen the preview before retrying.')
          return
        }
        saved += next.saved_patterns ?? 0
        remaining = pending
        key = next.analysis_key
        showResult(next)
      }
      setMessage(progress(saved, remaining) + '. Preview refreshed. Check the suggestions before applying.')
    } catch (err) {
      const data = isAxiosError<{ code?: string, saved_patterns?: number, pending_patterns?: number, data?: ApplyResult }>(err) ? err.response?.data : undefined
      const code = data?.code ?? ''
      const partial = data?.data
      if (code === 'ANALYSIS_INVALID' && partial?.dry_run && partial.saved_patterns) {
        showResult(partial)
        setMessage('')
        setError('Some suggestions were invalid. Analysis paused. Saved groups will be skipped if you continue. ' +
          progress(saved + partial.saved_patterns, partial.pending_patterns ?? 0))
        return
      }
      const reason = analysisErrors.get(code)
      if (!reason || ['PATTERN_CHANGED', 'ANALYSIS_SETTINGS', 'ANALYSIS_BUSY', 'ANALYSIS_SAVE'].includes(code)) {
        setResult(undefined)
      }
      if (code === 'ANALYSIS_SAVE') saved += data?.saved_patterns ?? 0
      setMessage('')
      setError((reason ?? 'Could not confirm the last batch. Reopen the preview and check usage before retrying.') +
        ' Last confirmed progress · ' + progress(saved, data?.pending_patterns ?? remaining))
    }
  }

  function showResult(next: ApplyResult) {
    next.groups?.sort((a, b) => Number(!!b.create) - Number(!!a.create) || Number(b.changes_category) - Number(a.changes_category) || b.count - a.count)
    setResult(next)
  }

  async function run(action: 'preview' | 'analyze' | 'apply' | 'undo') {
    setBusy(true)
    setError('')
    try {
      if (action === 'undo') {
        if (!result?.run_id) return
        const undo = await undoApplyRun(result.run_id)
        setMessage(formatUndoResult(undo) + (undo.retained_categories ? ' Categories still in use were kept.' : ''))
        setResult(undefined)
        onChange()
        return
      }
      if (action === 'analyze') {
        if (result) await analyze(result)
        return
      }
      const apply = action === 'apply'
      const next = await applyRules('organize', !apply, apply && groups.length ? applySelection(selected, skip) : undefined)
      if (apply && skip.length && !selected.length) setMessage('Skipped selected groups. No transactions changed.')
      else if (next.dry_run && next.groups?.length) setMessage('')
      else setMessage(formatApplyResult(next, 'organize'))
      showResult(next)
      if (!apply) {
        setStep(1)
        setDrafts({})
        setChoices({})
        setDecisions({})
        setIncludeReady(true)
      }
      if (apply) onChange()
    } catch {
      setError(action === 'undo' ? 'Could not undo. Check the latest run in Rules.' :
        'Could not finish organizing. Preview again to check what remains.')
      setResult(undefined)
      setMessage('')
      if (action === 'apply' || action === 'undo') onChange()
    } finally {
      setBusy(false)
    }
  }

  function groupRow(original: Assignment) {
    const g = byKey.get(original.key)!
    const target = g.to
    const budget = g.budget_to
    const state = decision(g)
    const label = [g.merchant, g.purpose].filter(Boolean).join(' · ') + ' · ' + number(g.count) + (g.direction === 'debit' ? ' out' : ' in')
    const keepLabel = 'Keep ' + g.from + ' · review only'
    const evidence = g.evidence?.replaceAll('_', ' ').toLowerCase()
    return <div key={g.key} className="space-y-2 py-3">
      <div className="flex items-center justify-between gap-2">
        <label className="flex min-h-10 items-center gap-2 font-medium">
          {!g.blocked && <input type="checkbox" disabled={busy}
            checked={state === 'apply'} onChange={e => setDecisions({ ...decisions, [g.key]: e.target.checked ? 'apply' : 'later' })} />}
          {label}
        </label>
        {!g.no_suggestion && <button type="button" disabled={busy} className="min-h-10 shrink-0 px-2 text-indigo-700"
          onClick={() => setDecisions({ ...decisions, [g.key]: state === 'skip' ? 'later' : 'skip' })}>{state === 'skip' ? 'Unskip' : 'Skip'}</button>}
      </div>
      {g.review && !original.ready && (g.can_keep || !g.no_suggestion) && <p className="text-xs text-amber-800">{g.reason}</p>}
      {g.review && <select aria-label={'Category for ' + g.merchant} disabled={busy}
        className={field} value={choices[g.key] ?? ''}
        onChange={e => {
          setChoices({ ...choices, [g.key]: e.target.value })
          setDecisions({ ...decisions, [g.key]: 'later' })
        }}>
        <option value="">{original.reviewOnly ? keepLabel : original.blocked ? 'Choose a category…' : (original.creation ? 'Create ' : '') + original.to}</option>
        {proposals.filter(p => p.draft.mode === 'create' && !p.groups.some(row => row.key === g.key)).map(p =>
          <option key={p.key} value={p.key}>Create {destination(p.draft, options)}</option>)}
        {g.can_keep && !original.reviewOnly && <option value={g.from_id}>{keepLabel}</option>}
        {options.filter(o => !g.can_keep || o.id !== g.from_id).map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
      </select>}
      <p>{target === g.from ? g.from + ' unchanged' : g.from + ' → ' + target}</p>
      <details className="text-xs">
        <summary className="cursor-pointer py-2 text-indigo-700">Details, report and budget</summary>
        <p>{accountName(g.account_id)} · {g.source === 'plaid' ? 'Plaid' : g.source} · Sample {g.sample}</p>
        {(!g.review || (g.no_suggestion && !g.can_keep)) && <p>{g.reason}</p>}
        {evidence && <p>Bank details · {evidence}</p>}
        <p>Report · {target === g.from ? g.from + ' unchanged' : g.from + ' → ' + target} · <AmountDisplay amount={g.amount} currency={g.symbol} /></p>
        <p>Budget · {budget === g.budget_from ? budget + ' unchanged' : g.budget_from + ' → ' + budget}</p>
        {g.changes_tags && <p>Automatic tags will change.</p>}
      </details>
    </div>
  }

  const firstReview = !groups.length ? 4 : proposals.length ? 2 : 3
  const applyLabel = !groups.length ? 'Apply to all personal accounts' : count ? 'Apply to ' + transactions(count) : skipLabel
  const nextLabel = step === 1 ? 'Continue' : step === 2 ? 'Assign transactions' : step === 3 ?
    (hasSelection ? 'Preview changes' : 'Nothing selected') : applyLabel

  return <>
    <button type="button" disabled={busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={() => void run('preview')}>
      {busy && !result ? 'Checking…' : 'Organize transactions'}
    </button>
    {(result || message || error) && <ModalShell size="2xl" fullscreen aria-label="Organize transactions">
      <header className="shrink-0 border-b border-gray-200 px-5 pb-3 pt-2">
        <div className="flex items-center justify-between gap-2">
          <h2 className="font-semibold">Organize transactions</h2>
          <button type="button" disabled={busy} className="min-h-11 text-sm text-indigo-700"
            onClick={() => { setMessage(''); setError(''); setResult(undefined) }}>Close</button>
        </div>
        {result?.dry_run && <ol className="flex gap-1.5 text-xs font-medium">
          {steps.map((title, i) => <li key={title} aria-current={step === i + 1 ? 'step' : undefined}
            className={'grow border-t-4 pt-1 ' + (step > i ? 'border-indigo-600 text-indigo-700' : 'border-gray-200 text-gray-500')}>
            {i === 1 && !proposals.length ? '–' : step > i + 1 ? '✓' : i + 1} {title}
          </li>)}
        </ol>}
      </header>
      <div key={result?.dry_run ? step : 'result'} className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-5 text-sm text-gray-700">
        {!result?.dry_run && <>
          {message && <p role="status">{message}</p>}
          {error && <p role="alert">{error}</p>}
          {result?.run_id && <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void run('undo')}>Undo organization</button>}
        </>}
        {result?.dry_run && step === 1 && <>
          <h3 className="text-xl font-semibold text-gray-900">Review your history</h3>
          <p>All personal accounts · All dates · {number(result.scanned)} scanned</p>
          <div className="space-y-2 rounded-xl bg-indigo-50 p-4 text-indigo-950">
            <p className="font-semibold">Local results and saved analysis</p>
            <p>{transactions(total(rows.filter(g => !g.review)))} ready · {number(proposals.length)} {proposals.length === 1 ? 'new category' : 'new categories'} proposed</p>
            <p>Continue with these results without sending anything.</p>
          </div>
          {result.inbox && <ReviewScope inbox={result.inbox} onTransfers={!busy && onTransfers ? () => {
            setResult(undefined)
            setError('')
            setMessage('')
            onTransfers()
          } : undefined} />}
          <section className="space-y-3 rounded-xl border border-gray-200 p-4">
            <h4 className="font-semibold">Optional AI analysis</h4>
            {result.model ? <>
              <p>{result.model} · {groupCount(result.pending_patterns ?? 0)} without a saved analysis</p>
              {!!result.pending_patterns && <>
                <p>Send eligible merchant names, direction, counts and categories from history. API charges may apply. Saved groups are skipped.</p>
                <button type="button" disabled={busy} className="min-h-11 w-full rounded-lg border border-indigo-200 font-semibold text-indigo-700 disabled:opacity-50"
                  onClick={() => void run('analyze')}>Analyze history with AI</button>
              </>}
            </> : <p>Choose a model and enable categorization in Settings to analyze history.</p>}
            {error && <p role="alert" className="text-amber-900">{error}</p>}
            {message && <p role="status">{message}</p>}
          </section>
          <p>Manual categories, personal tags and splits stay intact. A matching rule can add a removed tag again. Nothing changes until you apply.</p>
        </>}
        {result?.dry_run && step === 2 && <>
          <h3 className="text-xl font-semibold text-gray-900">Confirm categories</h3>
          <p>Decide once for all matching merchants. You’ll choose transactions next.</p>
          {proposals.map(p => <CategoryEditor key={p.key} proposal={p} options={options} onChange={draft => changeDraft(p, draft)} />)}
          <p>Only categories used by selected transactions will be created when you apply.</p>
        </>}
        {result?.dry_run && step === 3 && <>
          <h3 className="text-xl font-semibold text-gray-900">Assign transactions</h3>
          <Selection groups={selected} inbox={result.inbox} />
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>{transactions(total(ready))} ready</span>
            {hasSelection && <button type="button" className="min-h-11 text-indigo-700" onClick={() => toggleReady(false)}>Clear selection</button>}
            {ready.some(g => decision(g) !== 'apply') && <button type="button" className="min-h-11 text-indigo-700" onClick={() => toggleReady(true)}>Select ready</button>}
          </div>
          <div className="divide-y divide-gray-200 border-y border-gray-200">
            <GroupList title={<span className="text-amber-800">{groupCount(ambiguous.length)} to check</span>} groups={ambiguous}
              hint="Check one group at a time. Keep only marks it reviewed. Changing the category saves your choice. Skip hides the suggestion.">{groupRow}</GroupList>
            {groupBy(rows.filter(g => g.ready), g => byKey.get(g.key)!.to).map(([target, matches]) =>
              <GroupList key={target} title={target} groups={matches}
                bulk={<label className="flex min-h-11 items-center gap-2 font-medium">
                  <input type="checkbox" checked={matches.every(g => decision(g) === 'apply')} onChange={e => {
                    const updated = { ...decisions }
                    for (const g of matches) updated[g.key] = e.target.checked ? 'apply' : 'later'
                    setDecisions(updated)
                  }} />Select all for {target}
                </label>}
                hint="Uncheck to leave a group alone. Skip hides the suggestion when you apply.">{groupRow}</GroupList>)}
            <GroupList title="Declined" groups={declined} hint="Leave unchanged or choose another category.">{groupRow}</GroupList>
            <GroupList title="Uncategorized" groups={rows.filter(g => g.no_suggestion && !g.from_id)} hint="No reliable suggestion. Choose a category and check the group to save your choice.">{groupRow}</GroupList>
            <GroupList title="Keep current category" groups={rows.filter(g => g.no_suggestion && g.from_id)} hint="Check a group to mark it reviewed without teaching a category. Choose a different category to save a personal choice.">{groupRow}</GroupList>
          </div>
        </>}
        {result?.dry_run && step === 4 && <>
          <h3 className="text-xl font-semibold text-gray-900">Preview changes</h3>
          {groups.length ? <Impact groups={selected} inbox={result.inbox} /> : <p>{message}</p>}
          {!!skip.length && <p>Hide suggestions for {transactions(total(skipped))}. Skipping does not change transactions.</p>}
          <p>Apply locally without an AI call. You can undo the latest transaction changes.</p>
        </>}
      </div>
      {result?.dry_run && <footer className="shrink-0 border-t border-gray-200 p-4 text-sm">
        {step === 2 && problem && <p role="alert" className="mb-2 text-red-700">{problem}</p>}
        {step === 3 && !!skip.length && !!count && <p className="mb-2 text-right">Also skip {transactions(total(skipped))}</p>}
        <div className="flex items-center justify-between gap-2">
          {step > 1 && <button type="button" disabled={busy} className="min-h-11 px-2 text-indigo-700"
            onClick={() => setStep(step === firstReview ? 1 : step - 1)}>Back</button>}
          {(groups.length > 0 || result.updated > 0) && <button key={step} type="button"
            disabled={busy || step === 2 && !!problem || step === 3 && !hasSelection}
            className="ml-auto min-h-11 rounded-lg bg-indigo-600 px-4 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600"
            onClick={() => step === 4 ? void run('apply') : setStep(step === 1 ? firstReview : step + 1)}>{nextLabel}</button>}
        </div>
      </footer>}
    </ModalShell>}
  </>
}
