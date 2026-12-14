import { isAxiosError } from 'axios'
import { useState, type ReactNode } from 'react'
import { applyRules, undoApplyRun } from '../api/categorizationRules'
import { formatApplyResult, formatUndoResult } from '../lib/ruleChanges'
import type { ApplyResult, PatternGroup } from '../types/categorizationRule'
import { ModalShell } from './ModalShell'
import { AmountDisplay } from './AmountDisplay'

type Decision = 'apply' | 'skip' | 'later'
const number = (n: number) => n.toLocaleString('en-US')
const transactions = (n: number) => number(n) + (n === 1 ? ' transaction' : ' transactions')
const total = (groups: PatternGroup[]) => groups.reduce((n, g) => n + g.count, 0)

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

function GroupList({ title, groups, hint, children }: {
  title: ReactNode
  groups: PatternGroup[]
  hint?: string
  children: (g: PatternGroup) => ReactNode
}) {
  const [open, setOpen] = useState(false)
  if (!groups.length) return null
  return <details onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer py-3 font-medium">{title} · {transactions(total(groups))}</summary>
    {open && <>
      {hint && <p className="pb-2 text-xs">{hint}</p>}
      <div className="divide-y divide-gray-200">{groups.map(children)}</div>
    </>}
  </details>
}

function Selection({ groups, choices }: { groups: PatternGroup[], choices: Record<string, number> }) {
  let category = 0, reviewOnly = 0, tags = 0, reviews = 0, manual = 0, sourceOnly = 0
  for (const g of groups) {
    const changed = choices[g.key] ? choices[g.key] !== g.from_id : g.changes_category
    if (changed) category += g.count
    if (g.marks_reviewed) reviews += g.count
    if (g.changes_tags) tags += g.count
    if (g.review) manual += g.count
    if (!changed && !g.review && !g.changes_tags) {
      if (g.marks_reviewed) reviewOnly += g.count
      else sourceOnly += g.count
    }
  }
  return <div role="status" className="space-y-1 rounded-lg bg-indigo-50 p-4">
    <p className="text-base font-semibold text-indigo-950">{transactions(total(groups))} selected</p>
    {groups.length > 0 && <>
      <p>Category changes · {number(category)}</p>
      <p>Marked reviewed only · {number(reviewOnly)}</p>
      {tags > 0 && <p>Automatic tag changes · {number(tags)}</p>}
      {sourceOnly > 0 && <p>Category source only · {number(sourceOnly)}</p>}
      {manual > 0 && <p>Saved as your category choices · {number(manual)}</p>}
      <p className="text-xs">Marked reviewed in total · {number(reviews)}</p>
    </>}
    <p className="pt-1 text-xs">Preview only. Apply locally without an AI call.</p>
  </div>
}

export function OrganizeTransactions({ onChange, accountName }: {
  onChange: () => void
  accountName: (id: number) => string | undefined
}) {
  const [result, setResult] = useState<ApplyResult>()
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [decisions, setDecisions] = useState<Record<string, Decision>>({})
  const [choices, setChoices] = useState<Record<string, number>>({})
  const [includeReady, setIncludeReady] = useState(true)
  const groups = result?.groups ?? []
  const ready = groups.filter(g => !g.review)
  const proposals = groups.filter(g => g.review && !g.no_suggestion)
  const uncategorized = groups.filter(g => g.no_suggestion && !g.from_id)
  const unchanged = groups.filter(g => g.no_suggestion && g.from_id)
  const decision = (g: PatternGroup) => decisions[g.key] ?? (includeReady && !g.review ? 'apply' : 'later')
  const selectedGroups = groups.filter(g => decision(g) === 'apply')
  const selected = selectedGroups.map(g => g.key)
  const skipped = groups.filter(g => decision(g) === 'skip')
  const skip = skipped.map(g => g.key)
  const count = total(selectedGroups)
  const skipLabel = 'Skip ' + transactions(total(skipped))

  function resetSelection(selectReady: boolean) {
    setDecisions({})
    setChoices({})
    setIncludeReady(selectReady)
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
      const picks = Object.fromEntries(selected.filter(k => choices[k]).map(k => [k, choices[k]]))
      const next = await applyRules('organize', !apply, apply && groups.length ? { selected, skip, choices: picks } : undefined)
      if (apply && skip.length && !selected.length) setMessage('Skipped selected groups. No transactions changed.')
      else if (next.dry_run && next.groups?.length) setMessage('')
      else setMessage(formatApplyResult(next, 'organize'))
      showResult(next)
      if (action === 'preview') resetSelection(true)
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

  function groupRow(g: PatternGroup) {
    const choice = result?.options?.find(o => o.id === choices[g.key])
    const target = choice?.name ?? g.to
    const budget = choice?.budget ?? g.budget_to
    const pickFirst = g.review && !g.changes_category
    const state = decision(g)
    const label = g.merchant + ' · ' + number(g.count) + (g.direction === 'debit' ? ' out' : ' in')
    const evidence = g.evidence?.replaceAll('_', ' ').toLowerCase()
    return <div key={g.key} className="space-y-2 py-3">
      <div className="flex items-center justify-between gap-2">
        <label className="flex min-h-10 items-center gap-2 font-medium">
          {(!pickFirst || choice) && <input type="checkbox" disabled={busy}
            checked={state === 'apply'} onChange={e => setDecisions({ ...decisions, [g.key]: e.target.checked ? 'apply' : 'later' })} />}
          {label}
        </label>
        {!g.no_suggestion && <button type="button" disabled={busy} className="min-h-10 shrink-0 px-2 text-indigo-700"
          onClick={() => setDecisions({ ...decisions, [g.key]: state === 'skip' ? 'later' : 'skip' })}>{state === 'skip' ? 'Unskip' : 'Skip'}</button>}
      </div>
      {g.review && !g.no_suggestion && <p className="text-xs text-amber-800">{g.reason}</p>}
      {g.review && <select aria-label={'Category for ' + g.merchant} disabled={busy}
        className="min-h-10 w-full rounded-md border border-gray-300 px-2" value={choice?.id ?? 0}
        onChange={e => {
          setChoices({ ...choices, [g.key]: Number(e.target.value) })
          setDecisions({ ...decisions, [g.key]: 'later' })
        }}>
        <option value={0}>{pickFirst ? 'Choose a category…' : (g.create ? 'Create ' + (g.parent ? g.parent + ' / ' : '') : '') + g.to}</option>
        {result?.options?.map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
      </select>}
      <p>{target === g.from ? g.from + ' unchanged' : g.from + ' → ' + target}</p>
      <details className="text-xs">
        <summary className="cursor-pointer py-2 text-indigo-700">Details, report and budget</summary>
        <p>{accountName(g.account_id)} · {g.source === 'plaid' ? 'Plaid' : g.source} · Sample {g.sample}</p>
        {(!g.review || g.no_suggestion) && <p>{g.reason}</p>}
        {evidence && <p>Bank details · {evidence}</p>}
        <p>Report · {target === g.from ? g.from + ' unchanged' : g.from + ' → ' + target} · <AmountDisplay amount={g.amount} currency={g.symbol} /></p>
        <p>Budget · {budget === g.budget_from ? budget + ' unchanged' : g.budget_from + ' → ' + budget}</p>
        {g.changes_tags && <p>Automatic tags will change.</p>}
      </details>
    </div>
  }

  return (
    <>
      <button type="button" disabled={busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={() => void run('preview')}>
        {busy && !result ? 'Checking…' : 'Organize transactions'}
      </button>
      {(result || message || error) && (
        <ModalShell size="2xl" aria-label="Organize transactions">
          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain p-5 text-sm text-gray-700">
            <div>
              <h2 className="text-lg font-semibold text-gray-900">Organize transactions</h2>
              <p>All personal accounts · All dates</p>
            </div>
            {message && (!result?.dry_run || !groups.length) && <p role="status">{message}</p>}
            {error && !result && <p role="alert">{error}</p>}
            {result?.dry_run && <>
              {!!groups.length && <>
                <Selection groups={selectedGroups} choices={choices} />
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span>{number(result.scanned)} scanned</span>
                  {selected.length + skip.length > 0 ?
                    <button type="button" disabled={busy} className="min-h-10 text-indigo-700" onClick={() => resetSelection(false)}>Clear selection</button> :
                    !!ready.length && <button type="button" disabled={busy} className="min-h-10 text-indigo-700" onClick={() => resetSelection(true)}>Select ready</button>}
                </div>
              </>}
              <div className="divide-y divide-gray-200 border-y border-gray-200">
                <GroupList title="Ready" groups={ready} hint="Uncheck to leave a group alone. Skip hides the suggestion when you apply.">{groupRow}</GroupList>
                <GroupList title={<span className="text-amber-800">{number(proposals.length)} {proposals.length === 1 ? 'group' : 'groups'} to check</span>} groups={proposals}
                  hint="Choose a category if needed, then check to save as your choice. Skip hides a suggestion when you apply. Leave unchecked to decide later.">{groupRow}</GroupList>
                <GroupList title="Uncategorized" groups={uncategorized} hint="No reliable suggestion. Choose a category and check the group to save your choice.">{groupRow}</GroupList>
                <GroupList title="Keep current category" groups={unchanged} hint="No change needed. To save a personal choice, pick a category and check the group.">{groupRow}</GroupList>
                <details>
                  <summary className="cursor-pointer py-3 font-medium">Optional AI analysis{result.model && !!result.pending_patterns && ' · May cost extra'}</summary>
                  {result.model ? <div className="space-y-2 pb-3">
                    <p>{result.model} · {groupCount(result.pending_patterns ?? 0)} without a saved analysis</p>
                    {!!result.pending_patterns && <>
                      <p>Send eligible merchant names, direction, counts and categories from history, regardless of your selection. API charges may apply. Saved groups are skipped. No transactions change until you apply.</p>
                      <button type="button" disabled={busy} className="min-h-10 font-medium text-indigo-700" onClick={() => void run('analyze')}>Analyze history with AI</button>
                    </>}
                    {error && <p role="alert">{error}</p>}
                    {groups.length > 0 && message && <p role="status">{message}</p>}
                  </div> : <p className="pb-3">Choose a model and enable categorization in Settings to analyze history.</p>}
                </details>
                <details>
                  <summary className="cursor-pointer py-3 font-medium">How local changes work</summary>
                  <p className="pb-3">Rules, bank categories and past choices are checked locally. Manual categories, personal tags and splits stay intact. A matching rule can add a removed tag again. Applying does not call AI.</p>
                </details>
              </div>
            </>}
          </div>
          <div className="shrink-0 border-t border-gray-200 p-4 text-sm">
            {result?.dry_run && !!skip.length && !!count && <p className="mb-2 text-right">Also skip {transactions(total(skipped))}</p>}
            <div className="flex items-center justify-between gap-2">
              <button type="button" disabled={busy} className="min-h-11 px-2" onClick={() => { setMessage(''); setError(''); setResult(undefined) }}>Close</button>
              {result?.dry_run && (!!groups.length || result.updated > 0) && (
                <button type="button" disabled={busy || !!groups.length && !count && !skip.length} className="min-h-11 rounded-md bg-indigo-600 px-3 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600" onClick={() => void run('apply')}>
                  {!groups.length ? 'Apply to all personal accounts' : count ? 'Apply to ' + transactions(count) : skip.length ? skipLabel : 'Nothing selected'}
                </button>
              )}
              {result?.run_id && (
                <button type="button" disabled={busy} className="min-h-11 px-3 font-medium text-indigo-700" onClick={() => void run('undo')}>Undo organization</button>
              )}
            </div>
          </div>
        </ModalShell>
      )}
    </>
  )
}
