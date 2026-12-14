import { useState } from 'react'
import { applyRules, undoApplyRun } from '../api/categorizationRules'
import { formatApplyResult, formatUndoResult } from '../lib/ruleChanges'
import type { ApplyResult } from '../types/categorizationRule'
import { ModalShell } from './ModalShell'
import { AmountDisplay } from './AmountDisplay'

type Decision = 'apply' | 'skip' | 'later'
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
  const groups = result?.groups ?? []
  const keys = (action: Decision) => groups.filter(g => decisions[g.key] === action).map(g => g.key)
  const selected = keys('apply')
  const skip = keys('skip')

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
      const apply = action === 'apply'
      let next = action === 'analyze' && result ? result : await applyRules('organize', !apply, apply && groups.length ? { selected, skip, choices } : undefined)
      if (action === 'analyze') {
        const maxCalls = next.pending_patterns ?? 0
        let calls = 0
        while (next.pending_patterns && calls < maxCalls) {
          setMessage('Analyzing history · ' + next.pending_patterns + ' groups remaining')
          next = await applyRules('organize', true, { analyze: true, analysis_key: result?.analysis_key })
          if (!next.calls) break
          calls += next.calls
        }
      }
      const reviews = next.groups?.filter(g => g.review).length ?? 0
      if (apply && skip.length && !selected.length) setMessage('Skipped selected groups. No transactions changed.')
      else if (reviews && !next.updated) setMessage('Nothing has changed. Choose which groups to apply below.')
      else setMessage(formatApplyResult(next, 'organize'))
      next.groups?.sort((a, b) => Number(!!b.create) - Number(!!a.create) || Number(b.review) - Number(a.review) || b.count - a.count)
      setResult(next)
      setChoices({})
      setDecisions(Object.fromEntries((next.groups ?? []).map(g => [g.key, g.review ? 'later' : 'apply'])))
      if (apply) onChange()
    } catch {
      setError(action === 'undo' ? 'Could not undo. Check the latest run in Rules.' :
        action === 'analyze' ? 'Could not finish analysis. Check the model and token in Settings. Completed groups are saved.' :
        'Could not finish organizing. Preview again to check what remains.')
      setResult(undefined)
      setMessage('')
      if (action === 'apply' || action === 'undo') onChange()
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <button type="button" disabled={busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={() => void run('preview')}>
        {busy && !message ? 'Checking…' : 'Organize transactions'}
      </button>
      {(message || error) && (
        <ModalShell size="2xl" aria-label="Organize transactions">
          <div className="space-y-3 p-5 text-sm text-gray-700">
            <h2 className="text-lg font-semibold text-gray-900">Organize all personal accounts</h2>
            <p>All dates. Rules, bank categories and past choices are checked locally. Manual categories, personal tags and splits stay intact. A matching rule can add a removed tag again.</p>
            {message && <p role="status">{message}</p>}
            {error && <p role="alert">{error}</p>}
            {result?.dry_run && <>
              {result.model ? <div className="rounded-md bg-indigo-50 p-3">
                <p>{result.model} · {result.pending_patterns ?? 0} groups without a saved analysis</p>
                {!!result.pending_patterns && <>
                  <p className="mt-1 text-xs">Send merchant names, direction, counts and categories from history. API charges may apply. No transactions change until you apply.</p>
                  <button type="button" disabled={busy} className="mt-2 min-h-9 font-medium text-indigo-700" onClick={() => void run('analyze')}>Analyze history with AI</button>
                </>}
              </div> : <p className="text-xs">To analyze history with AI, choose a model and enable categorization in Settings.</p>}
              {!!groups.length && <>
                <p>Check a group to apply it. Skip hides this suggestion. Leave unchecked to decide later.</p>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span>{groups.filter(g => g.review).length} groups need your decision</span>
                  <button type="button" disabled={busy} className="text-indigo-700" onClick={() => setDecisions({})}>Clear selection</button>
                </div>
                <div className="max-h-[42dvh] divide-y divide-gray-200 overflow-y-auto rounded-md border border-gray-200">
                  {groups.map(g => {
                    const choice = result.options?.find(o => o.id === choices[g.key])
                    const target = choice?.name ?? g.to
                    const budget = choice?.budget ?? g.budget_to
                    const checked = decisions[g.key] === 'apply'
                    const skipped = decisions[g.key] === 'skip'
                    return <div key={g.key} className="space-y-1 break-words p-3">
                      <div className="flex items-center justify-between gap-2">
                        <label className="flex items-center gap-2 font-medium">
                          <input type="checkbox" disabled={busy || target === 'Uncategorized' && g.review}
                            checked={checked} onChange={e => setDecisions({ ...decisions, [g.key]: e.target.checked ? 'apply' : 'later' })} />
                          {g.merchant} · {g.count} {g.direction === 'debit' ? 'out' : 'in'}
                        </label>
                        <button type="button" disabled={busy} className="min-h-9 shrink-0 px-2 text-indigo-700"
                          onClick={() => setDecisions({ ...decisions, [g.key]: skipped ? 'later' : 'skip' })}>{skipped ? 'Unskip' : 'Skip'}</button>
                      </div>
                      <p className="text-xs">{accountName(g.account_id)} · {g.source} · Sample {g.sample}</p>
                      <p className="text-xs">{g.review && <strong className="text-amber-800">Your decision · </strong>}{g.evidence} {g.reason}</p>
                      {g.review && <select aria-label={'Category for ' + g.merchant} disabled={busy}
                        className="max-w-full rounded-md border border-gray-300 p-1.5" value={choices[g.key] ?? 0}
                        onChange={e => {
                          setChoices({ ...choices, [g.key]: Number(e.target.value) })
                          setDecisions({ ...decisions, [g.key]: 'later' })
                        }}>
                        <option value={0}>{g.create ? 'Create ' + (g.parent ? g.parent + ' / ' : '') : ''}{g.to}</option>
                        {result.options?.map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
                      </select>}
                      <p>Report · {target === g.from ? g.from + ' unchanged' : g.from + ' → ' + target} · <AmountDisplay amount={g.amount} currency={g.symbol} /></p>
                      <p>Budget · {budget === g.budget_from ? budget + ' unchanged' : g.budget_from + ' → ' + budget}</p>
                    </div>
                  })}
                </div>
              </>}
            </>}
            <div className="flex flex-wrap justify-end gap-3">
              <button type="button" disabled={busy} className="min-h-10 px-3" onClick={() => { setMessage(''); setError(''); setResult(undefined) }}>Close</button>
              {result?.dry_run && (groups.length ? selected.length + skip.length > 0 : result.updated > 0) && (
                <button type="button" disabled={busy} className="min-h-10 rounded-md bg-indigo-600 px-4 font-medium text-white" onClick={() => void run('apply')}>
                  {groups.length ? 'Apply ' + selected.length + ' · Skip ' + skip.length : 'Apply to all personal accounts'}
                </button>
              )}
              {result?.run_id && (
                <button type="button" disabled={busy} className="min-h-10 px-3 font-medium text-indigo-700" onClick={() => void run('undo')}>Undo organization</button>
              )}
            </div>
          </div>
        </ModalShell>
      )}
    </>
  )
}
