import { useState } from 'react'
import { number } from '../../lib/organize'
import type { OrganizeEstimate, OrganizeRun } from '../../types/organize'
import { active, analysisErrors } from './useOrganize'

const button = 'btn'
const link = 'link min-h-10'
const day = (iso: string) => new Date(iso).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
const merchants = (n: number) => number(n) + (n === 1 ? ' merchant' : ' merchants')

// AnalysisStatus shows an analysis in progress, why it stopped, or that its
// suggestions are below.
export function AnalysisStatus({ run, busy, onPause, onContinue, onDiscard }: {
  run: OrganizeRun
  busy: boolean
  onPause: () => void
  onContinue: () => void
  onDiscard: () => void
}) {
  if (active(run)) {
    const done = Math.max(0, run.total - run.remaining)
    return <div role="status" className="space-y-3 pt-8 text-center">
      <h3 className="text-xl font-semibold text-ink">Analyzing transactions</h3>
      <div role="progressbar" aria-label="Analysis progress" aria-valuemin={0} aria-valuemax={Math.max(1, run.total)} aria-valuenow={done}
        className="h-2 overflow-hidden rounded-full bg-line">
        <div className="h-full rounded-full bg-accent transition-all" style={{ width: `${Math.max(5, done / Math.max(1, run.total) * 100)}%` }} />
      </div>
      <p className="text-sub">{number(done)} of {merchants(run.total)}</p>
      <p className="text-xs text-sub">Analysis runs on the server. You can close this page or switch devices; it keeps going. Nothing is applied automatically.</p>
      {run.state === 'paused' && <p className="text-warn">Paused. Continue when you are ready.</p>}
      <div className="flex justify-center gap-2">
        {run.state === 'paused'
          ? <button type="button" disabled={busy} className={button} onClick={onContinue}>Continue</button>
          : <button type="button" disabled={busy} className={button} onClick={onPause}>Pause</button>}
        <button type="button" disabled={busy} className={button} onClick={onDiscard}>Discard</button>
      </div>
    </div>
  }
  const unfinished = run.state === 'failed'
    ? `${analysisErrors[run.error_code ?? ''] ?? 'The analysis stopped.'} ${merchants(run.remaining)} not analyzed. Finished suggestions are below.`
    : run.failed ? `The model gave no readable answer for ${merchants(run.failed)}.` : ''
  if (unfinished) {
    return <div role="alert" className="note note-warn space-y-2">
      <p>{unfinished}</p>
      <div className="flex flex-wrap items-center gap-4">
        <button type="button" disabled={busy} className={link} onClick={onContinue}>Try again</button>
        <button type="button" disabled={busy} className={link} onClick={onDiscard}>Discard</button>
      </div>
    </div>
  }
  return <p className="note note-info flex flex-wrap items-center justify-between gap-2">
    <span>Results from the analysis on {day(run.updated_at)}</span>
    <button type="button" disabled={busy} className={link} onClick={onDiscard}>Discard</button>
  </p>
}

const depths: Record<string, string> = { none: 'None', low: 'Low', medium: 'Medium', high: 'High' }
const tokens = (n: number) => n < 1000 ? number(n) : number(Math.round(n / 1000)) + 'k'

// PreferencesPanel edits what the owner tells the model about categories. With
// an estimate it also confirms sending every merchant to the model again.
export function PreferencesPanel({ model, estimate, preferences, rules, busy, onSave, onCancel }: {
  model: string
  estimate?: OrganizeEstimate
  preferences: string
  rules: string
  busy: boolean
  onSave: (preferences: string) => void
  onCancel: () => void
}) {
  const [text, setText] = useState(preferences)
  const title = estimate ? 'Re-analyze all merchants' : 'Category preferences'
  return <section aria-label={title} className="space-y-3">
    <h3 className="text-xl font-semibold text-ink">{title}</h3>
    {estimate && <p>Asks {model} again about every merchant except the ones you or your rules decided, using your current categories. Nothing changes until you pick a suggestion.</p>}
    <div className="space-y-1">
      <label htmlFor="category-preferences" className="font-medium">Your preferences (optional)</label>
      <p id="category-preferences-help">Say in your own words how you want things sorted. The AI puts this first, also when it sorts new transactions.</p>
      <textarea id="category-preferences" aria-describedby="category-preferences-help" value={text} rows={4} disabled={busy}
        placeholder="Costco is always Groceries. Tea shops go in Coffee." onChange={e => setText(e.target.value)}
        className="input w-full" />
    </div>
    <details className="rounded-xl border border-line px-4 py-2">
      <summary className="min-h-8 cursor-pointer py-1 font-medium text-accent">What the AI is told every time</summary>
      <p className="py-2">Along with these rules it gets your categories, how similar transactions were filed, and each merchant’s names, bank category, and a few amounts and dates. It never gets account numbers, balances or contact details.</p>
      <pre className="whitespace-pre-wrap break-words border-t border-line py-2 font-sans text-xs text-sub">{rules}</pre>
    </details>
    {estimate && <p className="note">
      Estimate: {merchants(estimate.questions)} · {number(estimate.calls)} AI {estimate.calls === 1 ? 'call' : 'calls'} · about {tokens(estimate.input_tokens + estimate.output_tokens)} tokens
      {estimate.effort && <span className="block text-xs text-sub">Thinking depth: {depths[estimate.effort] ?? estimate.effort}. Change it in Settings.</span>}
    </p>}
    <div className="flex items-center justify-end gap-2">
      <button type="button" disabled={busy} className="link min-h-11 px-2" onClick={onCancel}>Cancel</button>
      <button type="button" disabled={busy} onClick={() => onSave(text.trim())}
        className="btn btn-primary">{estimate ? 'Start' : 'Save'}</button>
    </div>
  </section>
}
