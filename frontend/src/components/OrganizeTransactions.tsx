import { isAxiosError } from 'axios'
import { useEffect, useState, type ReactNode } from 'react'
import { useAuthStore } from '../store/authStore'
import { analysisAction, applyRules, getAnalysisJob, startAnalysis, undoApplyRun, type StartAnalysisInput } from '../api/categorizationRules'
import { describeRuleChanges, formatUndoResult } from '../lib/ruleChanges'
import type { AnalysisEstimate, AnalysisJob, ApplyResult, CategorySuggestion } from '../types/categorizationRule'
import { ModalShell } from './ModalShell'
import { AmountDisplay } from './AmountDisplay'
import { CategoryEditor, Impact } from './OrganizationPreview'
import { CategoryPicker } from './CategoryPicker'
import { NewCategoryDialog } from './NewCategoryDialog'
import {
  applySelection, assign, clean, destination, draftProblem, groupBy, number,
  ownProposal, proposalsFor, total, transactions, type Assignment, type CategoryDraft, type Proposal,
} from '../lib/organization'

// Opening the organizer only previews locally. When the confirmed model has
// pending merchants, the owner chooses whether to analyze new merchants or
// re-analyze every merchant before any paid request. Then: new categories
// (only when the analysis proposes some), one review list, and apply.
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
  ['ANALYSIS_BUDGET', 'The daily AI analysis budget is used up.'],
])
// These leave the preview out of date, so the list stays hidden until a retry.
const stale = ['PATTERN_CHANGED', 'ANALYSIS_BUSY', 'ANALYSIS_SAVE']
const staleApplyNotice = 'Transactions changed since the preview. Refreshing…'

// Preparation failures happen before any paid batch. Only a known server code
// gets a specific hint; a missing response is a connection failure and an
// unexplained response is a server failure.
function preparationError(err: unknown, task: 'prepare the re-analysis' | 'finish organizing' | 'undo the last run') {
  const data = isAxiosError<{ code?: string; error?: string }>(err) ? err.response?.data : undefined
  const code = data?.code ?? ''
  if (code && analysisErrors.has(code)) return analysisErrors.get(code)!
  if (!isAxiosError(err) || !err.response) {
    return `Could not reach the server to ${task}. Check your connection and try again.`
  }
  const detail = task !== 'prepare the re-analysis' && typeof data?.error === 'string'
    ? data.error.trim().slice(0, 200)
    : ''
  return detail ? `The server could not ${task}. ${detail}` : `The server could not ${task}. Try again.`
}

const changes = (r: ApplyResult) => describeRuleChanges({
  category: r.recategorized ?? 0, renamed: r.renamed ?? 0, hidden: r.hidden ?? 0,
  reviewed: r.marked_reviewed ?? 0, tagged: r.tagged ?? 0,
}, r.dry_run ? 'would' : 'did', 'organize')

const stillToReview = (n: number) =>
  n ? transactions(n) + (n === 1 ? ' still needs' : ' still need') + ' review' : 'Nothing left to review'

const tokens = (n: number) => n < 1000 ? number(n) : number(Math.round(n / 1000)) + 'k'
const dollars = (usd?: number) => usd === undefined ? 'price unknown for this model' : usd < 0.01 ? 'under $0.01' : 'about $' + usd.toFixed(2)
const depths: Record<string, string> = { none: 'None', low: 'Low', medium: 'Medium', high: 'High' }
const analysisDay = (iso: string) => {
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? iso.slice(0, 10)
    : date.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric', timeZone: 'UTC' })
}

// Re-analysis asks again about every merchant (#954). The owner sees the
// size and a labeled cost estimate before anything is sent.
function downloadScan(result: ApplyResult) {
  const report = { since: result.reanalyze_since, model: result.model, classification_prompt: result.classification_prompt ?? result.default_prompt, scan_rows: result.scan_rows }
  const url = URL.createObjectURL(new Blob([JSON.stringify(report)], { type: 'application/json' }))
  const link = document.createElement('a')
  link.download = 'offbook-scan-' + new Date().toISOString().replace(/[:.]/g, '-') + '.json'
  link.href = url
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function ReanalyzePanel({ model, estimate, busy, onStart, onCancel, guidance, original, onEstimate }: {
  guidance?: string
  original?: string
  onEstimate: (text: string) => void
  model: string
  estimate: AnalysisEstimate
  busy: boolean
  onStart: () => void
  onCancel: () => void
}) {
  const [draft, setDraft] = useState(guidance ?? original ?? '')
  const edited = draft.trim() !== (guidance ?? original ?? '')
  const tooLong = new TextEncoder().encode(draft.trim()).length > 8192
  const hasEstimate = estimate.patterns > 0 || estimate.calls > 0
  const summaryOnly = estimate.patterns === 0 && estimate.calls > 0
  return <section aria-label="Re-analyze all merchants" className="space-y-3">
    <h3 className="text-xl font-semibold text-gray-900">Re-analyze all merchants</h3>
    <p>{summaryOnly
      ? `Reviews your existing categories and their transactions with ${model} for read-only rename, merge or move suggestions. Completed merchant analysis is kept.`
      : `Asks ${model} again about every merchant, including ones you categorized yourself, using your current categories. Your own categories only change if you pick a suggestion.`}</p>
    {original && <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <label htmlFor="scan-guidance" className="font-medium">Classification prompt</label>
        <button type="button" className="min-h-10 text-sm text-indigo-700" disabled={busy || draft === original}
          onClick={() => setDraft(original)}>Restore default</button>
      </div>
      <textarea id="scan-guidance" value={draft} rows={5} disabled={busy}
        onChange={event => setDraft(event.target.value)} aria-describedby="scan-hint"
        className="w-full rounded-lg border border-gray-300 p-3 text-sm focus:outline-indigo-600" />
      <p id="scan-hint" className="text-sm text-gray-600">Only for this scan. Editing starts a new scan. Automatic classification keeps the shared default guidance.</p>
      {tooLong && <p role="alert">Shorten the prompt to 8 KB or less.</p>}
    </div>}
    {edited ? <p>Update the estimate before starting. This won’t call the model.</p> : hasEstimate ? <p className="rounded-xl bg-gray-50 p-4">
      Estimate: {number(estimate.patterns)} {estimate.patterns === 1 ? 'merchant' : 'merchants'} · {number(estimate.calls)} AI {estimate.calls === 1 ? 'call' : 'calls'} · about {tokens(estimate.input_tokens + estimate.output_tokens)} tokens · {dollars(estimate.usd)} (estimate)
      <span className="block text-xs text-gray-600">Thinking depth: {depths[estimate.effort] ?? estimate.effort}. Change it in Settings.</span>
      {summaryOnly && <span className="block text-xs text-gray-600">Only the existing-category review remains. Saved merchant analysis will not be sent again.</span>}
    </p> : <p>No merchants to analyze.</p>}
    <div className="flex items-center justify-end gap-2">
      <button type="button" disabled={busy} className="min-h-11 px-2 text-indigo-700" onClick={onCancel}>Cancel</button>
      <button type="button" disabled={busy || tooLong || (edited ? !draft.trim() : !hasEstimate)} onClick={() => edited ? onEstimate(draft.trim()) : onStart()}
        className="min-h-11 rounded-lg bg-indigo-600 px-4 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600">{edited ? 'Update estimate' : 'Start'}</button>
    </div>
    <p className="text-xs text-gray-600">Analysis runs on the server after you start. You can close this page or switch devices and it keeps going. Nothing is applied automatically.</p>
  </section>
}

const suggestionActions: Record<string, string> = { rename: 'Rename', merge: 'Merge', move: 'Move' }

function suggestionImpact(usage: CategorySuggestion['usage']) {
  const count = (n: number, one: string, many: string) => number(n) + ' ' + (n === 1 ? one : many)
  const parts = [count(usage.transactions, 'transaction', 'transactions')]
  if (usage.splits) parts.push(count(usage.splits, 'split', 'splits'))
  if (usage.rules) parts.push(count(usage.rules, 'rule', 'rules'))
  if (usage.budgets) parts.push(count(usage.budgets, 'budget', 'budgets'))
  if (usage.subcategories) parts.push(count(usage.subcategories, 'subcategory', 'subcategories'))
  return parts.join(' · ')
}

function CategorySuggestionList({ suggestions }: { suggestions: CategorySuggestion[] }) {
  if (!suggestions.length) return null
  return <section aria-label="Suggested category changes" className="space-y-2 rounded-xl border border-indigo-200 bg-indigo-50/60 p-4">
    <h3 className="text-base font-semibold text-gray-900">Suggested category changes</h3>
    <p className="text-xs text-gray-600">Suggestions only. Applying transactions below does not change existing categories.</p>
    <div className="space-y-2">
      {suggestions.map((s, i) => <article key={s.action + ':' + s.category_id + ':' + i} className="space-y-1 rounded-lg bg-surface p-3">
        <p className="font-medium">{suggestionActions[s.action] ?? s.action} · {s.category}</p>
        <p><span className="text-gray-500">Before:</span> {s.before} <span aria-hidden="true">→</span> <span className="text-gray-500">After:</span> {s.after}</p>
        <p>{s.reason}</p>
        {!!s.examples?.length && <p className="text-xs text-gray-600">Examples: {s.examples.join(' · ')}</p>}
        <p className="text-xs text-gray-600">Impact: {suggestionImpact(s.usage)}</p>
      </article>)}
    </div>
  </section>
}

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
  // Keeps the last applied run's Undo available after discarding the rest of
  // the round refreshes the preview.
  const [undoRunId, setUndoRunId] = useState<number>()
  const [busy, setBusy] = useState(false)
  const [job, setJob] = useState<AnalysisJob>()
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [picks, setPicks] = useState<Record<string, boolean>>({})
  const [step, setStep] = useState(0)
  const [drafts, setDrafts] = useState<Record<string, CategoryDraft>>({})
  const [choices, setChoices] = useState<Record<string, string>>({})
  // Categories added from a row's picker, and the row adding one now.
  const [own, setOwn] = useState<Proposal[]>([])
  const [adding, setAdding] = useState<{ key: string, name: string }>()
  // The re-analysis offered for confirmation, then the pass in progress.
  const [offer, setOffer] = useState<ApplyResult>()
  const [since, setSince] = useState<string>()
  // First-screen choice when the confirmed model has pending merchants.
  const [choosing, setChoosing] = useState(false)
  const [errorKind, setErrorKind] = useState<'ordinary' | 'scan' | 'offer' | 'preview'>()
  const [activePrompt, setActivePrompt] = useState<string>()
  const [retryOfferPrompt, setRetryOfferPrompt] = useState<string>()
  const [working, setWorking] = useState('')
  const scan = since ? { reanalyze: true, since, classification_prompt: activePrompt } : {}
  const groups = result?.groups ?? []
  const options = result?.options ?? []
  const canManageCategories = useAuthStore((s) => s.user?.is_admin === true)
  const proposals = canManageCategories ? proposalsFor(groups, options, drafts) : []
  const staged = [...proposals, ...own]
  const problem = draftProblem(staged, options)
  const rows = groups.map(g => assign(g, staged, options))
  const assigned = groups.map((g, i) => choices[g.key] ? assign(g, staged, options, choices[g.key]) : rows[i])
  const byKey = new Map(assigned.map(g => [g.key, g]))
  const picked = (g: Assignment) => picks[g.key] ?? byKey.get(g.key)!.ready
  const selected = assigned.filter(g => !g.blocked && picked(g))
  const count = total(selected)
  const left = result?.inbox && Math.max(0, result.inbox.total - selected.reduce((n, g) => n + (g.unreviewed ?? 0), 0))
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

  const passForJob = (job: AnalysisJob) => job.reanalyze && job.since
    ? { reanalyze: true, since: job.since, ...(job.classification_prompt ? { classification_prompt: job.classification_prompt } : {}) }
    : undefined

  async function previewForJob(job: AnalysisJob) {
    return applyRules('organize', true, passForJob(job))
  }

  async function finishJob(job: AnalysisJob) {
    try {
      const next = await previewForJob(job)
      if (job.reanalyze && job.since) {
        setSince(job.since)
        setActivePrompt(job.classification_prompt)
      }
      setJob(undefined)
      setChoosing(false)
      setError('')
      setErrorKind(undefined)
      reset(next)
    } catch (err) {
      setJob(undefined)
      setError(preparationError(err, 'finish organizing'))
      setErrorKind(job.reanalyze ? 'scan' : 'ordinary')
    }
  }

  async function failJob(job: AnalysisJob) {
    setJob(job)
    setError('')
    setErrorKind(undefined)
    if (job.reanalyze && job.since) {
      setSince(job.since)
      setActivePrompt(job.classification_prompt)
    }
    try {
      const next = await previewForJob(job)
      if (stale.includes(job.error_code ?? '')) setResult(undefined)
      else reset(next)
      setChoosing(false)
    } catch {
      setResult(undefined)
    }
  }

  useEffect(() => {
    if (!job || (job.state !== 'running' && job.state !== 'paused')) return
    let cancelled = false
    let timer: number | undefined
    async function poll() {
      try {
        const next = await getAnalysisJob()
        if (cancelled) return
        if (!next || next.id !== job!.id) {
          await refreshAfterDiscard('This analysis is no longer current.')
          return
        }
        if (next.state === 'discarded') {
          await refreshAfterDiscard(next.discard_note || 'This analysis was discarded.')
          return
        }
        if (next.state === 'completed') {
          await finishJob(next)
          return
        }
        if (next.state === 'failed') {
          await failJob(next)
          return
        }
        setJob(next)
        schedule(next.state === 'paused' ? 750 : 250)
      } catch {
        if (!cancelled) schedule(1000)
      }
    }
    function schedule(delay: number) {
      timer = window.setTimeout(() => { void poll() }, delay)
    }
    schedule(150)
    return () => {
      cancelled = true
      if (timer !== undefined) window.clearTimeout(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [job?.id, job?.state])

  function jobFailureMessage(job: AnalysisJob) {
    const base = analysisErrors.get(job.error_code ?? 'ANALYSIS_UNAVAILABLE') ?? 'Analysis stopped.'
    if (job.summary_state === 'failed' && job.remaining_groups === 0) {
      return base + ' Existing category suggestions could not be completed.'
    }
    return base + ' ' + groupCount(job.remaining_groups) + ' not analyzed.'
  }

  async function retryFailedJob(target: AnalysisJob) {
    const code = target.error_code ?? ''
    if (target.summary_state !== 'failed' &&
      (target.reanalyze || code === 'PATTERN_CHANGED' || code === 'ANALYSIS_SAVE' || code === 'ANALYSIS_BUSY' || code === 'ANALYSIS_SETTINGS')) {
      setJob(undefined)
      if (target.reanalyze) await run('scan-retry')
      else await run('retry-ordinary')
      return
    }
    setBusy(true)
    setError('')
    try {
      const next = await analysisAction('retry')
      if (!next) {
        setJob(undefined)
        return
      }
      if (next.state === 'discarded') {
        await refreshAfterDiscard(next.discard_note || 'This analysis was discarded.')
        return
      }
      setJob(next)
      if (next.state === 'completed') await finishJob(next)
      else if (next.state === 'failed') await failJob(next)
    } catch (err) {
      const code = isAxiosError<{ code?: string }>(err) ? err.response?.data?.code ?? '' : ''
      setJob(undefined)
      setError(analysisErrors.get(code) ?? preparationError(err, 'finish organizing'))
    } finally {
      setBusy(false)
    }
  }

  async function toggleJob() {
    if (!job) return
    setBusy(true)
    try {
      const next = await analysisAction(job.state === 'paused' ? 'resume' : 'pause')
      if (!next) return
      if (next.state === 'discarded') {
        await refreshAfterDiscard(next.discard_note || 'This analysis was discarded.')
        return
      }
      setJob(next)
      if (next.state === 'completed') await finishJob(next)
      else if (next.state === 'failed') await failJob(next)
    } catch {
      // Keep the job visible; the next status poll retries.
    } finally {
      setBusy(false)
    }
  }

  async function startBackgroundJob(pass: StartAnalysisInput, pendingCount: number) {
    try {
      const started = await startAnalysis(pass)
      if (!started) throw new Error('missing analysis job')
      if (started.state === 'discarded') {
        await refreshAfterDiscard(started.discard_note || 'This analysis was discarded.')
        return
      }
      setJob(started)
      if (started.state === 'completed') await finishJob(started)
      else if (started.state === 'failed') await failJob(started)
    } catch (err) {
      const data = isAxiosError<{ code?: string; pending_patterns?: number }>(err) ? err.response?.data : undefined
      const code = data?.code ?? ''
      if (code && analysisErrors.has(code)) {
        setError(analysisErrors.get(code)! + ' ' + groupCount(data?.pending_patterns ?? pendingCount) + ' not analyzed.')
      } else if (pass.reanalyze) {
        setError(preparationError(err, 'prepare the re-analysis'))
      } else {
        setError(preparationError(err, 'finish organizing'))
      }
      setErrorKind(pass.reanalyze ? 'scan' : 'ordinary')
    }
  }

  function adoptPreviewJob(next: ApplyResult) {
    if (!next.analysis_job) return false
    const active = next.analysis_job
    setJob(active)
    setChoosing(false)
    if (active.reanalyze && active.since) {
      setSince(active.since)
      setActivePrompt(active.classification_prompt)
    }
    return true
  }

  function showResult(next: ApplyResult) {
    next.groups?.sort((a, b) => Number(!!b.create) - Number(!!a.create) || Number(b.changes_category) - Number(a.changes_category) || b.count - a.count)
    setResult(next)
  }

  function clearRoundState() {
    setJob(undefined)
    setResult(undefined)
    setOffer(undefined)
    setSince(undefined)
    setActivePrompt(undefined)
    setRetryOfferPrompt(undefined)
    setChoosing(false)
    setError('')
    setErrorKind(undefined)
    setDrafts({})
    setChoices({})
    setPicks({})
    setOwn([])
    setAdding(undefined)
    setStep(0)
  }

  async function refreshAfterDiscard(note: string) {
    clearRoundState()
    setMessage(note)
    try {
      const next = await applyRules('organize', true)
      reset(next)
      setChoosing(!!next.model && (next.pending_patterns ?? 0) > 0)
      adoptPreviewJob(next)
    } catch (err) {
      setMessage('')
      setError(preparationError(err, 'finish organizing'))
      setErrorKind('preview')
    }
  }

  async function discardRound(target: AnalysisJob) {
    setBusy(true)
    setError('')
    setErrorKind(undefined)
    setMessage('')
    try {
      const discarded = await analysisAction('discard', target.id)
      await refreshAfterDiscard(discarded?.discard_note || 'Analysis discarded.')
    } catch (err) {
      const code = isAxiosError<{ code?: string }>(err) ? err.response?.data?.code ?? '' : ''
      setError(analysisErrors.get(code) ?? preparationError(err, 'finish organizing'))
      setErrorKind('preview')
    } finally {
      setBusy(false)
    }
  }

  function close() {
    setMessage('')
    setError('')
    setErrorKind(undefined)
    setResult(undefined)
    setOffer(undefined)
    setSince(undefined)
    setActivePrompt(undefined)
    setChoosing(false)
    setJob(undefined)
    setUndoRunId(undefined)
  }

  async function cancelOffer() {
    if (!since || (result?.dry_run && !result.pending_patterns)) {
      setError('')
      setOffer(undefined)
      return
    }
    setOffer(undefined)
    setError('')
    setErrorKind(undefined)
    setSince(undefined)
    setActivePrompt(undefined)
    setChoosing(false)
    setBusy(true)
    try {
      const next = await applyRules('organize', true)
      reset(next)
      setChoosing(!!next.model && (next.pending_patterns ?? 0) > 0)
    } catch (err) {
      setError(preparationError(err, 'finish organizing'))
    } finally {
      setBusy(false)
    }
  }

  type Restore = {
    picks: Record<string, boolean>
    choices: Record<string, string>
    drafts: Record<string, CategoryDraft>
    own: Proposal[]
  }

  function reset(next: ApplyResult, restore?: Restore) {
    const keys = new Set((next.groups ?? []).map(g => g.key))
    const keptChoices = Object.fromEntries(Object.entries(restore?.choices ?? {}).filter(([key]) => keys.has(key)))
    const keptOwnKeys = new Set(Object.values(keptChoices))
    showResult(next)
    setStep(0)
    setDrafts(restore?.drafts ?? {})
    setChoices(keptChoices)
    setPicks(Object.fromEntries(Object.entries(restore?.picks ?? {}).filter(([key]) => keys.has(key))))
    setOwn((restore?.own ?? []).filter(p => keptOwnKeys.has(p.key)))
  }

  function choose(key: string, value: string) {
    setChoices(c => ({ ...c, [key]: value }))
    setPicks(p => ({ ...p, [key]: true }))
  }

  // Validates like a proposed category: an existing name is refused and the
  // name of one already waiting to be created selects that one.
  function stageCategory(key: string, name: string, parent?: number) {
    if (!canManageCategories) return 'Only an instance administrator can add shared categories.'
    const same = staged.find(p => p.draft.mode === 'create' && clean(p.draft.name).toLowerCase() === clean(name).toLowerCase())
    if (same && same.draft.parent === parent) {
      choose(key, same.key)
    } else {
      const added = ownProposal(name, parent)
      const problem = draftProblem([...staged, added], options)
      if (problem) return problem
      setOwn([...own, added])
      choose(key, added.key)
    }
    setAdding(undefined)
    return null
  }

  async function run(action: 'preview' | 'analyze-new' | 'retry-ordinary' | 'apply' | 'undo' | 'offer' | 'scan-retry' | 'reanalyze', guidance = activePrompt, restore?: Restore): Promise<boolean | undefined> {
    setBusy(true)
    setError('')
    setErrorKind(undefined)
    setMessage('')
    setWorking(action === 'offer' ? 'Preparing the re-analysis estimate. This won’t call the model.'
      : action === 'scan-retry' ? 'Refreshing the estimate for the remaining work. This won’t call the model.'
      : action === 'preview' && restore ? staleApplyNotice
      : action === 'preview' || action === 'retry-ordinary' ? 'Checking transactions and building choices…'
      : '')
    try {
      if (action === 'undo') {
        const runId = result?.run_id ?? undoRunId
        if (!runId) return
        const undo = await undoApplyRun(runId)
        setMessage(formatUndoResult(undo) + (undo.retained_categories ? ' Categories still in use were kept.' : ''))
        setUndoRunId(undefined)
        setResult(undefined)
        onChange()
        return
      }
      if (action === 'offer') {
        setRetryOfferPrompt(guidance)
        const updated = await applyRules('organize', true, { reanalyze: true, classification_prompt: guidance })
        if (!updated.estimate) {
          setError('Automatic categorization is off or not set up. Turn it on in Settings, then try again.')
          setErrorKind('offer')
          return
        }
        if (guidance && (updated.classification_prompt ?? updated.default_prompt) !== guidance) {
          setError('Could not confirm this prompt. Refresh the estimate before starting.')
          setErrorKind('offer')
          return
        }
        setOffer(updated)
        return
      }
      if (action === 'scan-retry') {
        if (!since) return
        const refreshed = await applyRules('organize', true, scan)
        if (!refreshed.estimate) {
          setOffer(undefined)
          setError('Automatic categorization is off or not set up. Turn it on in Settings, then try again.')
          setErrorKind('scan')
          return
        }
        setJob(undefined)
        setOffer(refreshed)
        setError('')
        setErrorKind(undefined)
        return
      }
      if (action === 'reanalyze') {
        if (!offer?.reanalyze_since) return
        const pass = { reanalyze: true, since: offer.reanalyze_since, classification_prompt: offer.classification_prompt, analysis_key: offer.analysis_key }
        setActivePrompt(pass.classification_prompt)
        setSince(pass.since)
        setOffer(undefined)
        setChoosing(false)
        reset(offer)
        if (offer.model && (offer.pending_patterns || offer.estimate?.calls)) await startBackgroundJob(pass, offer.pending_patterns ?? 0)
        return
      }
      if (action === 'analyze-new') {
        if (!result?.model || !result.pending_patterns) return
        setChoosing(false)
        const pass: StartAnalysisInput = { analysis_key: result.analysis_key }
        if (since) {
          pass.reanalyze = true
          pass.since = since
          if (activePrompt) pass.classification_prompt = activePrompt
        }
        await startBackgroundJob(pass, result.pending_patterns)
        return
      }
      if (action === 'retry-ordinary') {
        const next = await applyRules('organize', true)
        reset(next)
        setChoosing(false)
        if (adoptPreviewJob(next)) return
        if (next.model && next.pending_patterns) await startBackgroundJob({ analysis_key: next.analysis_key }, next.pending_patterns)
        return
      }
      if (action === 'preview') {
        const next = await applyRules('organize', true, since ? scan : undefined)
        const round = next.analysis_round
        if (!since && !next.analysis_job && round?.state === 'completed' && round.reanalyze && round.since) {
          const pass = { reanalyze: true, since: round.since, ...(round.classification_prompt ? { classification_prompt: round.classification_prompt } : {}) }
          const restored = await applyRules('organize', true, pass)
          setSince(round.since)
          setActivePrompt(round.classification_prompt)
          reset(restored)
          setChoosing(false)
          adoptPreviewJob(restored)
          return true
        }
        reset(next, restore)
        setChoosing(!since && !!next.model && (next.pending_patterns ?? 0) > 0)
        adoptPreviewJob(next)
        return true
      }
      const next = await applyRules('organize', false, groups.length ? { ...applySelection(selected), ...scan } : since ? scan : undefined)
      if (next.run_id) setUndoRunId(next.run_id)
      setResult(next)
      setMessage((changes(next) || 'Nothing changed') + '.' + (left === undefined ? '' : ' ' + stillToReview(left) + '.'))
      onChange()
    } catch (err) {
      if (action === 'offer' || action === 'scan-retry') {
        const code = isAxiosError<{ code?: string }>(err) ? err.response?.data?.code ?? '' : ''
        setError(analysisErrors.get(code) ?? preparationError(err, 'prepare the re-analysis'))
        setErrorKind(action === 'scan-retry' ? 'scan' : 'offer')
        return false
      }
      if (action === 'preview' || action === 'retry-ordinary') {
        setError(preparationError(err, 'finish organizing'))
        setErrorKind(action === 'retry-ordinary' ? 'ordinary' : 'preview')
        setResult(undefined)
        return false
      }
      const responseData = isAxiosError<{ code?: string; error?: string }>(err) ? err.response?.data : undefined
      if (action === 'apply' && responseData?.code === 'PATTERN_CHANGED') {
        const refreshed = await run('preview', undefined, { picks, choices, drafts, own })
        if (refreshed) setMessage(staleApplyNotice)
        return refreshed
      }
      if (action === 'apply' && responseData?.code === 'ORGANIZE_SELECTION_INVALID') {
        const reason = typeof responseData.error === 'string' ? responseData.error.trim() : ''
        setError(reason || 'Check the selection and try again.')
        return false
      }
      if (action === 'undo') {
        setErrorKind(undefined)
        setError(preparationError(err, 'undo the last run'))
        setResult(undefined)
        onChange()
        return false
      }
      setErrorKind(action === 'analyze-new' ? 'ordinary' : undefined)
      setError(preparationError(err, 'finish organizing'))
      setResult(undefined)
      onChange()
      return false
    } finally {
      setWorking('')
      setBusy(false)
    }
  }

  function retry() {
    if (errorKind === 'scan') void run('scan-retry')
    else if (errorKind === 'ordinary') void run('retry-ordinary')
    else if (errorKind === 'offer') void run('offer', retryOfferPrompt)
    else void run('preview')
  }

  function groupRow(original: Assignment) {
    const g = byKey.get(original.key)!
    const label = [g.merchant, g.purpose].filter(Boolean).join(' · ') + ' · ' + number(g.count) + (g.direction === 'debit' ? ' out' : ' in')
    const keepLabel = 'Keep ' + g.from
    const evidence = g.evidence?.replaceAll('_', ' ').toLowerCase()
    const markOnly = !!g.review_only
    // An uncategorized pending expense is waiting for the bank, not for a
    // review tick when it cannot be analyzed (split/hidden or unnamed). An
    // analyzable pending group follows the normal analysis flow below.
    const pendingWaiting = markOnly && g.from_id === 0 && (g.status ?? '').split(' · ').includes('Pending')
    const showReason = g.review && !original.ready && (g.can_keep || !g.no_suggestion || g.from_id === 0)
    return <div key={g.key} className="space-y-2 py-3">
      <label className="flex min-h-10 items-center gap-2 font-medium">
        {!g.blocked && <input type="checkbox" disabled={busy}
          checked={picked(g)} onChange={e => setPicks({ ...picks, [g.key]: e.target.checked })} />}
        {label}
      </label>
      {markOnly ? (pendingWaiting
        ? <div className="space-y-1 text-xs text-amber-800">
          <p><span className="font-medium">Pending · waiting for the bank to post.</span> This is not an analysis failure. Pending purchases are not sent for category suggestions until they post.</p>
          <p>Leave it unchecked and keep organizing other transactions; you do not need to mark it reviewed. To set a category now, close this and choose one on the transaction; it carries over when it posts.</p>
          {(g.status ?? '').includes('Split') && <p>Its split details stay as they are.</p>}
        </div>
        : <p className="text-xs text-amber-800">{g.status} · Marks reviewed only. Keeps the current category and splits.</p>)
        : <>
          {g.pending && <p className="text-xs text-amber-800">Pending · this purchase has not posted yet. You can analyze it now; its category choice carries over when it posts.</p>}
          {showReason && <p className="text-xs text-amber-800">{g.reason}</p>}
          {g.limitation && !g.reason?.includes(g.limitation) && <p className="text-xs text-amber-800">{g.limitation}</p>}
        </>}
      {g.review && !markOnly && <CategoryPicker label={'Category for ' + g.merchant} disabled={busy} value={choices[g.key] ?? ''}
        placeholder="Choose a category…"
        extras={[
          { value: '', label: original.keepOnly ? keepLabel : original.blocked ? 'Choose a category…' : (original.creation ? 'Create ' : 'Suggested · ') + original.to },
          ...staged.filter(p => p.draft.mode === 'create' && !p.groups.some(row => row.key === g.key))
            .map(p => ({ value: p.key, label: 'Create ' + destination(p.draft, options) })),
          ...g.can_keep && !original.keepOnly ? [{ value: String(g.from_id), label: keepLabel }] : [],
        ]}
        categories={options.filter(o => !g.can_keep || o.id !== g.from_id)}
        onChange={value => choose(g.key, value)}
        onNew={canManageCategories ? (name => setAdding({ key: g.key, name })) : undefined} />}
      {!g.blocked && <p>{g.to === g.from ? g.from + ' unchanged' : g.from + ' → ' + g.to}</p>}
      <details className="text-xs">
        <summary className="cursor-pointer py-2 text-indigo-700">Details</summary>
        <p>{accountName(g.account_id)} · {g.source === 'plaid' ? 'Plaid' : g.source} · Latest {g.sample}</p>
        {!markOnly && !showReason && (!g.review || (g.no_suggestion && !g.can_keep)) && <p>{g.reason}</p>}
        {evidence && <p>Bank category · {evidence}</p>}
        <p>Total · <AmountDisplay amount={g.amount} currency={g.symbol} /></p>
        {g.budget_to !== g.budget_from && <p>Budget · {g.budget_from} → {g.budget_to}</p>}
        {g.changes_tags && <p>Automatic tags change.</p>}
      </details>
    </div>
  }

  const isAiChange = (g: Assignment) => g.review && !g.create && !g.review_only && g.from !== 'Uncategorized' && g.changes_category
  const aiChanges = rows.filter(isAiChange)
  const remainingRows = rows.filter(g => !isAiChange(g))
  const decide = remainingRows.filter(g => !g.ready)
  const prepared = remainingRows.filter(g => g.ready)
  const applyLabel = groups.length ? 'Apply to ' + transactions(count) : 'Apply'
  const nextLabel = current === 2 && !count ? 'Nothing selected' : current === 3 ? applyLabel : 'Continue'
  const shown = steps.map((title, n) => [title, n + 1] as const).filter(([, n]) => n >= first)
  const activeJob = job && (job.state === 'running' || job.state === 'paused') ? job : undefined
  const failedJob = job && job.state === 'failed' ? job : undefined
  const discardTarget = activeJob ?? failedJob ?? (!offer ? result?.analysis_round : undefined)
  const restoredRound = since && result?.analysis_round?.state === 'completed' && result.analysis_round.reanalyze &&
    result.analysis_round.since === since ? result.analysis_round : undefined
  const preview = result?.dry_run && !activeJob && !offer ? result : undefined
  const pending = preview?.pending_patterns ?? 0
  const choosingAnalysis = !!preview?.model && pending > 0 && (choosing && !since || !!restoredRound)
  const work = !!preview && (groups.length > 0 || !choosingAnalysis && preview.updated > 0)
  const modelName = preview?.model?.split(' / ').pop() ?? 'the model'
  // Offered on the first screen, once per pass, when a model is set up.
  const canReanalyze = !!preview?.model && !since && !choosingAnalysis && (!work || current === first)

  return <>
    <button type="button" disabled={busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={() => void run('preview')}>
      {busy && !result ? 'Checking…' : 'Organize transactions'}
    </button>
    {(result || offer || message || error || job || (busy && working)) && <ModalShell size="2xl" fullscreen aria-label="Organize transactions">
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
        {!activeJob && !failedJob && restoredRound?.since && <p role="status" className="rounded-xl bg-indigo-50 p-4 text-indigo-900">
          {`Results from the analysis on ${analysisDay(restoredRound.since)}`}
        </p>}
        {activeJob && <div role="status" className="space-y-3 pt-8 text-center">
          <h3 className="text-xl font-semibold text-gray-900">Analyzing transactions</h3>
          <div role="progressbar" aria-label="Analysis progress" aria-valuemin={0} aria-valuemax={Math.max(1, activeJob.total_groups)} aria-valuenow={activeJob.completed_groups} className="h-2 overflow-hidden rounded-full bg-gray-200">
            <div className="h-full rounded-full bg-indigo-600 transition-all" style={{ width: `${Math.max(5, activeJob.completed_groups / Math.max(1, activeJob.total_groups) * 100)}%` }} />
          </div>
          <p className="text-sm text-gray-600">Completed {activeJob.completed_groups} {activeJob.completed_groups === 1 ? 'group' : 'groups'} · Remaining {activeJob.remaining_groups} · Failed {activeJob.failed_groups}</p>
          <p className="text-xs text-gray-600">Analysis runs on the server. You can close this page or switch devices; it keeps going. Nothing is applied automatically.</p>
          {activeJob.state === 'paused' && <p className="text-sm text-amber-800">Paused. Continue when you are ready.</p>}
          {activeJob.state === 'running' && activeJob.error_code === 'ANALYSIS_BUDGET' && <p className="text-sm text-amber-800">Waiting for the daily AI analysis budget to reset.</p>}
          <div className="flex justify-center gap-2">
            <button type="button" disabled={busy} className="min-h-10 rounded-lg border border-gray-300 px-4 py-2 font-medium text-gray-800 disabled:text-gray-400" onClick={() => void toggleJob()}>
              {activeJob.state === 'paused' ? 'Continue' : 'Pause'}
            </button>
            <button type="button" disabled={busy} className="min-h-10 rounded-lg border border-gray-300 px-4 py-2 font-medium text-gray-800 disabled:text-gray-400" onClick={() => void discardRound(activeJob)}>
              Discard
            </button>
          </div>
        </div>}
        {busy && working && !activeJob && <p role="status" className="rounded-xl bg-gray-50 p-4 text-gray-700">{working}</p>}
        {!activeJob && !failedJob && error && <div role="alert" className="space-y-2 rounded-xl bg-amber-50 p-4 text-amber-900">
          <p>{error}</p>
          <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={retry}>Try again</button>
        </div>}
        {!activeJob && failedJob && <div role="alert" className="space-y-2 rounded-xl bg-amber-50 p-4 text-amber-900">
          <p>{jobFailureMessage(failedJob)}</p>
          <p className="text-xs">Completed {failedJob.completed_groups} {failedJob.completed_groups === 1 ? 'group' : 'groups'} · Remaining {failedJob.remaining_groups} · Failed {failedJob.failed_groups}. {failedJob.summary_state === 'failed' && failedJob.remaining_groups === 0 ? 'Analyzed groups are saved below; Try again only retries the existing category suggestions.' : 'Saved suggestions stay available below; Try again only retries unfinished groups.'}</p>
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void retryFailedJob(failedJob)}>Try again</button>
            <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void discardRound(failedJob)}>Discard</button>
          </div>
        </div>}
        {!activeJob && !failedJob && discardTarget && !offer && <p className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-gray-200 px-4 py-2">
          <span className="text-gray-600">Unapplied suggestions from this analysis round.</span>
          <button type="button" disabled={busy} className="min-h-10 font-medium text-indigo-700" onClick={() => void discardRound(discardTarget)}>Discard</button>
        </p>}
        {!activeJob && !failedJob && message && <p role="status" className="rounded-xl bg-gray-50 p-4 text-gray-700">{message}</p>}
        {!activeJob && !failedJob && result?.discard_note && result.discard_note !== message &&
          <p role="status" className="rounded-xl bg-gray-50 p-4 text-gray-700">{result.discard_note}</p>}
        {!activeJob && !failedJob && result?.dry_run && !!result.category_suggestions?.length &&
          <CategorySuggestionList suggestions={result.category_suggestions} />}
        {!activeJob && (result?.run_id ?? undoRunId) && <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void run('undo')}>Undo</button>}
        {offer?.estimate && !activeJob && <ReanalyzePanel key={offer.reanalyze_since} original={offer.default_prompt}
          guidance={offer.classification_prompt} onEstimate={text => void run('offer', text)} model={offer.model?.split(' / ').pop() ?? 'the model'} estimate={offer.estimate} busy={busy}
          onStart={() => void run('reanalyze')} onCancel={() => void cancelOffer()} />}
        {choosingAnalysis && <section aria-label="Choose how to analyze" className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-gray-200 px-4 py-2">
          <span className="text-gray-600">{groupCount(pending)} not analyzed yet. Nothing is sent to {modelName} until you choose.</span>
          <div className="flex flex-wrap items-center gap-2">
            <button type="button" disabled={busy} className="min-h-10 rounded-lg bg-indigo-600 px-4 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600" onClick={() => void run('analyze-new')}>Analyze new merchants</button>
            <button type="button" disabled={busy} className="min-h-10 font-medium text-indigo-700" onClick={() => void run('offer')}>Re-analyze all merchants</button>
          </div>
        </section>}
        {since && preview?.model && !pending && !error && <div className="flex flex-wrap items-center gap-4">
          <button type="button" disabled={busy} className="min-h-10 font-medium text-indigo-700"
            onClick={() => void run('offer')}>Edit prompt and re-analyze</button>
          {!!preview.scan_rows?.length && <button type="button" disabled={busy} className="min-h-10 font-medium text-indigo-700"
            onClick={() => downloadScan(preview)}>Download {number(preview.scan_rows.length)} ledger rows (JSON)</button>}
        </div>}
        {canReanalyze && <p className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-gray-200 px-4 py-2">
          <span className="text-gray-600">Changed models or categories?</span>
          <button type="button" disabled={busy} className="min-h-10 font-medium text-indigo-700" onClick={() => void run('offer')}>Re-analyze all merchants</button>
        </p>}
        {preview && !work && !pending && <p role="status">Nothing to organize.</p>}
        {work && <h3 className="text-xl font-semibold text-gray-900">{titles[current - 1]}</h3>}
        {work && current === 1 && proposals.map(p =>
          <CategoryEditor key={p.key} proposal={p} options={options} onChange={draft => changeDraft(p, draft)} />)}
        {work && current === 2 && <>
          {aiChanges.length > 0 && <section className="space-y-1">
            <h4 className="font-semibold text-gray-900">AI would change existing categories · {transactions(total(aiChanges))}</h4>
            <div className="divide-y divide-gray-200 border-y border-gray-200">{aiChanges.map(groupRow)}</div>
          </section>}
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
    {canManageCategories && adding && <NewCategoryDialog initialName={adding.name} onCancel={() => setAdding(undefined)}
      stage={{ parents: options.filter(o => o.can_parent), submit: (name, parent) => stageCategory(adding.key, name, parent) }} />}
  </>
}
