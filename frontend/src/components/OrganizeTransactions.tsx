import { isAxiosError } from 'axios'
import { useState, type ReactNode } from 'react'
import { applyRules, undoApplyRun } from '../api/categorizationRules'
import { describeRuleChanges, formatUndoResult } from '../lib/ruleChanges'
import type { AnalysisEstimate, ApplyResult } from '../types/categorizationRule'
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
])
// These leave the preview out of date, so the list stays hidden until a retry.
const stale = ['PATTERN_CHANGED', 'ANALYSIS_BUSY', 'ANALYSIS_SAVE']

// Preparation failures happen before any paid batch. Only a known server code
// gets a specific hint; a missing response is a connection failure and an
// unexplained response is a server failure.
function preparationError(err: unknown, task: 'prepare the re-analysis' | 'finish organizing') {
  const data = isAxiosError<{ code?: string }>(err) ? err.response?.data : undefined
  const code = data?.code ?? ''
  if (code && analysisErrors.has(code)) return analysisErrors.get(code)!
  if (!isAxiosError(err) || !err.response) {
    return `Could not reach the server to ${task}. Check your connection and try again.`
  }
  return `The server could not ${task}. Try again.`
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
  return <section aria-label="Re-analyze all merchants" className="space-y-3">
    <h3 className="text-xl font-semibold text-gray-900">Re-analyze all merchants</h3>
    <p>Asks {model} again about every merchant, including ones you categorized yourself, using your current categories. Your own categories only change if you pick a suggestion.</p>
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
    {edited ? <p>Update the estimate before starting. This won’t call the model.</p> : estimate.patterns ? <p className="rounded-xl bg-gray-50 p-4">
      Estimate: {number(estimate.patterns)} {estimate.patterns === 1 ? 'merchant' : 'merchants'} · {number(estimate.calls)} AI {estimate.calls === 1 ? 'call' : 'calls'} · about {tokens(estimate.input_tokens + estimate.output_tokens)} tokens · {dollars(estimate.usd)} (estimate)
      <span className="block text-xs text-gray-600">Thinking depth: {depths[estimate.effort] ?? estimate.effort}. Change it in Settings.</span>
    </p> : <p>No merchants to analyze.</p>}
    <div className="flex items-center justify-end gap-2">
      <button type="button" disabled={busy} className="min-h-11 px-2 text-indigo-700" onClick={onCancel}>Cancel</button>
      <button type="button" disabled={busy || tooLong || (edited ? !draft.trim() : !estimate.patterns)} onClick={() => edited ? onEstimate(draft.trim()) : onStart()}
        className="min-h-11 rounded-lg bg-indigo-600 px-4 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600">{edited ? 'Update estimate' : 'Start'}</button>
    </div>
    <p className="text-xs text-gray-600">This page sends each batch. Keep it open while the analysis runs; closing the page stops the remaining batches. Nothing is charged automatically.</p>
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
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState<[number, number]>()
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
  const proposals = proposalsFor(groups, options, drafts)
  const staged = [...proposals, ...own]
  const problem = draftProblem(staged, options)
  const rows = groups.map(g => assign(g, staged, options))
  const assigned = groups.map((g, i) => choices[g.key] ? assign(g, staged, options, choices[g.key]) : rows[i])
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
  async function analyze(preview: ApplyResult, pass: { reanalyze?: boolean, since?: string } = scan) {
    setErrorKind(undefined)
    let key = preview.analysis_key
    let remaining = preview.pending_patterns ?? 0
    const all = remaining
    // Groups whose reply was unusable stay pending; skip them for the rest
    // of this run so one bad batch cannot stop the others.
    let deferred: string[] = []
    try {
      while (remaining > deferred.length) {
        setProgress([all - remaining + deferred.length, all])
        const next = await applyRules('organize', true, { ...pass, analyze: true, analysis_key: key, ...(deferred.length ? { deferred } : {}) })
        const pending = next.pending_patterns ?? 0
        const failed = next.failed_tasks ?? []
        if (!next.dry_run || (pending >= remaining && !failed.length) || (!next.calls && pending)) {
          setResult(undefined)
          setError('Analysis stopped. ' + groupCount(remaining) + ' not analyzed.')
          setErrorKind(pass.reanalyze ? 'scan' : 'ordinary')
          return
        }
        deferred = [...deferred, ...failed]
        remaining = pending
        key = next.analysis_key
        showResult(next)
      }
      if (deferred.length) {
        setErrorKind(pass.reanalyze ? 'scan' : 'ordinary')
        setError(analysisErrors.get('ANALYSIS_INVALID') + ' ' + groupCount(deferred.length) + ' not analyzed.')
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
      setErrorKind(pass.reanalyze ? 'scan' : 'ordinary')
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

  function close() {
    setMessage('')
    setError('')
    setErrorKind(undefined)
    setResult(undefined)
    setOffer(undefined)
    setSince(undefined)
    setActivePrompt(undefined)
    setChoosing(false)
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
    } catch {
      setError('Could not finish organizing.')
    } finally {
      setBusy(false)
    }
  }

  function reset(next: ApplyResult) {
    showResult(next)
    setStep(0)
    setDrafts({})
    setChoices({})
    setPicks({})
    setOwn([])
  }

  function choose(key: string, value: string) {
    setChoices(c => ({ ...c, [key]: value }))
    setPicks(p => ({ ...p, [key]: true }))
  }

  // Validates like a proposed category: an existing name is refused and the
  // name of one already waiting to be created selects that one.
  function stageCategory(key: string, name: string, parent?: number) {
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

  async function run(action: 'preview' | 'analyze-new' | 'retry-ordinary' | 'apply' | 'undo' | 'offer' | 'scan-retry' | 'reanalyze', guidance = activePrompt) {
    setBusy(true)
    setError('')
    setErrorKind(undefined)
    setMessage('')
    setWorking(action === 'offer' ? 'Preparing the re-analysis estimate. This won’t call the model.'
      : action === 'scan-retry' ? 'Refreshing the estimate for the remaining work. This won’t call the model.'
      : action === 'preview' || action === 'retry-ordinary' ? 'Checking transactions and building choices…'
      : '')
    try {
      if (action === 'undo') {
        if (!result?.run_id) return
        const undo = await undoApplyRun(result.run_id)
        setMessage(formatUndoResult(undo) + (undo.retained_categories ? ' Categories still in use were kept.' : ''))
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
        setOffer(refreshed)
        setError('')
        setErrorKind(undefined)
        return
      }
      if (action === 'reanalyze') {
        if (!offer?.reanalyze_since) return
        const pass = { reanalyze: true, since: offer.reanalyze_since, classification_prompt: offer.classification_prompt }
        setActivePrompt(pass.classification_prompt)
        setSince(pass.since)
        setOffer(undefined)
        setChoosing(false)
        reset(offer)
        if (offer.model && offer.pending_patterns) await analyze(offer, pass)
        return
      }
      if (action === 'analyze-new') {
        if (!result?.model || !result.pending_patterns) return
        setChoosing(false)
        await analyze(result)
        return
      }
      if (action === 'retry-ordinary') {
        const next = await applyRules('organize', true)
        reset(next)
        setChoosing(false)
        if (next.model && next.pending_patterns) await analyze(next)
        return
      }
      if (action === 'preview') {
        const next = await applyRules('organize', true, since ? scan : undefined)
        reset(next)
        setChoosing(!since && !!next.model && (next.pending_patterns ?? 0) > 0)
        return
      }
      const next = await applyRules('organize', false, groups.length ? { ...applySelection(selected), ...scan } : since ? scan : undefined)
      setResult(next)
      setMessage((changes(next) || 'Nothing changed') + '.' + (left === undefined ? '' : ' ' + stillToReview(left) + '.'))
      onChange()
    } catch (err) {
      if (action === 'offer' || action === 'scan-retry') {
        const code = isAxiosError<{ code?: string }>(err) ? err.response?.data?.code ?? '' : ''
        setError(analysisErrors.get(code) ?? preparationError(err, 'prepare the re-analysis'))
        setErrorKind(action === 'scan-retry' ? 'scan' : 'offer')
        return
      }
      if (action === 'preview' || action === 'retry-ordinary') {
        setError(preparationError(err, 'finish organizing'))
        setErrorKind(action === 'retry-ordinary' ? 'ordinary' : 'preview')
        setResult(undefined)
        return
      }
      setErrorKind(action === 'analyze-new' ? 'ordinary' : undefined)
      setError(action === 'undo' ? 'Could not undo. Check the latest run in Rules.' : 'Could not finish organizing.')
      setResult(undefined)
      onChange()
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
        onNew={name => setAdding({ key: g.key, name })} />}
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

  const decide = rows.filter(g => !g.ready)
  const prepared = rows.filter(g => g.ready)
  const applyLabel = groups.length ? 'Apply to ' + transactions(count) : 'Apply'
  const nextLabel = current === 2 && !count ? 'Nothing selected' : current === 3 ? applyLabel : 'Continue'
  const shown = steps.map((title, n) => [title, n + 1] as const).filter(([, n]) => n >= first)
  const preview = result?.dry_run && !progress && !offer ? result : undefined
  const pending = preview?.pending_patterns ?? 0
  const choosingAnalysis = choosing && !!preview?.model && pending > 0 && !since
  const work = !!preview && (groups.length > 0 || !choosingAnalysis && preview.updated > 0)
  const modelName = preview?.model?.split(' / ').pop() ?? 'the model'
  // Offered on the first screen, once per pass, when a model is set up.
  const canReanalyze = !!preview?.model && !since && !choosingAnalysis && (!work || current === first)

  return <>
    <button type="button" disabled={busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={() => void run('preview')}>
      {busy && !result ? 'Checking…' : 'Organize transactions'}
    </button>
    {(result || offer || message || error || progress || (busy && working)) && <ModalShell size="2xl" fullscreen aria-label="Organize transactions">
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
          <p className="text-sm text-gray-600">This page sends each batch. Keep it open; closing the page stops the remaining batches. Nothing is charged automatically.</p>
        </div>}
        {busy && working && !progress && <p role="status" className="rounded-xl bg-gray-50 p-4 text-gray-700">{working}</p>}
        {!progress && error && <div role="alert" className="space-y-2 rounded-xl bg-amber-50 p-4 text-amber-900">
          <p>{error}</p>
          <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={retry}>Try again</button>
        </div>}
        {!progress && !result?.dry_run && <>
          {message && <p role="status">{message}</p>}
          {result?.run_id && <button type="button" disabled={busy} className="min-h-11 font-medium text-indigo-700" onClick={() => void run('undo')}>Undo</button>}
        </>}
        {offer?.estimate && !progress && <ReanalyzePanel key={offer.reanalyze_since} original={offer.default_prompt}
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
    {adding && <NewCategoryDialog initialName={adding.name} onCancel={() => setAdding(undefined)}
      stage={{ parents: options.filter(o => o.can_parent), submit: (name, parent) => stageCategory(adding.key, name, parent) }} />}
  </>
}
