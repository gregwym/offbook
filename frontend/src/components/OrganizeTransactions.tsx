import { useState } from 'react'
import { applyRules, undoApplyRun } from '../api/categorizationRules'
import { formatApplyResult, formatUndoResult } from '../lib/ruleChanges'
import type { ApplyResult } from '../types/categorizationRule'
import { ModalShell } from './ModalShell'

export function OrganizeTransactions({ onChange }: { onChange: () => void }) {
  const [result, setResult] = useState<ApplyResult>()
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')

  async function run(action: 'preview' | 'apply' | 'undo') {
    setBusy(true)
    setError('')
    try {
      if (action === 'undo') {
        if (!result?.run_id) return
        setMessage(formatUndoResult(await undoApplyRun(result.run_id)))
        setResult(undefined)
      } else {
        const next = await applyRules('organize', action === 'preview')
        setMessage(formatApplyResult(next, 'organize'))
        setResult(next)
      }
      if (action !== 'preview') onChange()
    } catch {
      setError(action === 'undo' ? 'Could not undo. Check the latest run in Rules.' : 'Could not finish organizing. Preview again to check what remains.')
      setResult(undefined)
      setMessage('')
      if (action !== 'preview') onChange()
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
        <ModalShell aria-label="Organize transactions">
          <div className="space-y-4 p-5 text-sm text-gray-700">
            <h2 className="text-lg font-semibold text-gray-900">Organize all personal accounts</h2>
            <p>This covers all dates, regardless of list filters. Offbook checks your rules, past choices and eligible saved suggestions. It replaces automatic tags and keeps manual tags, manual categories and splits. A matching rule can add a removed tag again. If a match is missing, correct one example and run again. Conflicting choices need review.</p>
            {message && <p role="status">{message}</p>}
            {error && <p role="alert">{error}</p>}
            <div className="flex flex-wrap justify-end gap-3">
              <button type="button" disabled={busy} className="min-h-10 px-3" onClick={() => { setMessage(''); setError(''); setResult(undefined) }}>Close</button>
              {result?.dry_run && result.updated > 0 && (
                <button type="button" disabled={busy} className="min-h-10 rounded-md bg-indigo-600 px-4 font-medium text-white" onClick={() => void run('apply')}>
                  {busy ? 'Organizing…' : 'Apply to all personal accounts'}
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
