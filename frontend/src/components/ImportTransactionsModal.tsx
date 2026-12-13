import { isBrokerage } from '../lib/accountActions'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { AlertTriangle, Sparkles, UploadCloud, X } from 'lucide-react'
import { AmountDisplay } from './AmountDisplay'
import { DateDisplay } from './DateDisplay'
import {
  ImportError,
  ImportUnmappableError,
  commitImportJob,
  extractStatement,
  importTransactions,
  listImportHistory,
  undoImport,
} from '../api/transactions'
import { absDecimal, addDecimal } from '../lib/decimal'
import { isLiabilityType, type Account } from '../types/account'
import type { ColumnMapping, ImportHistoryEntry, ImportResult, ReconcileEffect } from '../types/transaction'
import { ImportDecisions, OpeningEffects } from './ImportDecisions'
import type { ImportReview } from '../types/transaction'
import { ModalShell } from './ModalShell'

type Props = {
  accounts: Account[]
  // Preselect this account when opened from a per-account affordance.
  initialAccountID?: number
  onClose: () => void
  // Called after a successful commit so the caller can refresh its list.
  onImported: (result: ImportResult) => void
  // Called after an import is undone so the caller can refresh its list.
  onUndone?: () => void
}

// The column pickers for manual CSV mapping, per amount shape (#542): one
// signed Amount column, or separate money-out (debit) and money-in (credit).
type AmountShape = 'single' | 'split'
type MappingKey = 'date' | 'amount' | 'debit' | 'credit' | 'description'
const FIELDS: Record<AmountShape, Array<{ key: MappingKey; label: string }>> = {
  single: [
    { key: 'date', label: 'Date' },
    { key: 'amount', label: 'Amount' },
    { key: 'description', label: 'Description' },
  ],
  split: [
    { key: 'date', label: 'Date' },
    { key: 'debit', label: 'Money out (debit)' },
    { key: 'credit', label: 'Money in (credit)' },
    { key: 'description', label: 'Description' },
  ],
}

// fileMode picks the pipeline from the selected file: deterministic CSV vs the
// AI document extractor (PDF/photo). Falls back to CSV for unknown types.
function fileMode(f: File): 'csv' | 'ai' {
  const t = f.type.toLowerCase()
  const name = f.name.toLowerCase()
  if (t === 'application/pdf' || t.startsWith('image/') || name.endsWith('.pdf') || /\.(png|jpe?g|gif|webp)$/.test(name)) {
    return 'ai'
  }
  return 'csv'
}

// ImportTransactionsModal drives statement import. CSV (#330) parses
// deterministically: preview → commit. PDF/photo (ADR-0019) routes through the
// user's AI provider: an explicit-consent "Extract with AI" call stages rows,
// which the user reviews (with per-row confidence + reconciliation) before
// committing. The backend dedups on re-import either way.
export function ImportTransactionsModal({ accounts, initialAccountID, onClose, onImported, onUndone }: Props) {
  const [accountID, setAccountID] = useState<string>(
    initialAccountID ? String(initialAccountID) : accounts[0] ? String(accounts[0].id) : '',
  )
  const [file, setFile] = useState<File | null>(null)
  const [preview, setPreview] = useState<ImportResult | null>(null)
  const [review, setReview] = useState<ImportReview>({})
  const [jobID, setJobID] = useState<number | null>(null)
  const [busy, setBusy] = useState<false | 'preview' | 'extract' | 'commit'>(false)
  const [error, setError] = useState<string | null>(null)
  // Acknowledgement gate: when AI extraction flags low-confidence rows, the
  // user must confirm they've reviewed before commit is enabled (ADR-0019 §4).
  const [reviewedAck, setReviewedAck] = useState(false)
  // AI duplicate-statement guard (#376): the backend refuses before any egress;
  // the user can knowingly override.
  const [duplicateBlocked, setDuplicateBlocked] = useState(false)
  // Per-account import history (#376), keyed by the account it was fetched for
  // so a stale response never shows under another account (loading = no match).
  // Bumped after an undo so the history refetches: undoing one import can
  // unblock an older one (#522).
  const [historyVersion, setHistoryVersion] = useState(0)
  const [historyState, setHistoryState] = useState<{
    accountID: string
    entries: ImportHistoryEntry[]
    failed: boolean
  } | null>(null)
  // CSV manual-mapping fallback.
  const [headers, setHeaders] = useState<string[] | null>(null)
  const [mapping, setMapping] = useState<Partial<ColumnMapping>>({})
  const [amountShape, setAmountShape] = useState<AmountShape>('single')
  // Negate every CSV amount, for exports that list purchases as positive.
  const [flipSign, setFlipSign] = useState(false)

  const account = useMemo(
    () => accounts.find((a) => String(a.id) === accountID),
    [accounts, accountID],
  )
  const mode = file ? fileMode(file) : 'csv'
  const needsManualMapping = headers !== null
  const mappingComplete =
    !!mapping.date && !!mapping.description &&
    (amountShape === 'single' ? !!mapping.amount : !!mapping.debit || !!mapping.credit)

  useEffect(() => {
    if (!accountID) return
    let cancelled = false
    listImportHistory(Number(accountID))
      .then((entries) => { if (!cancelled) setHistoryState({ accountID, entries, failed: false }) })
      .catch(() => { if (!cancelled) setHistoryState({ accountID, entries: [], failed: true }) })
    return () => { cancelled = true }
  }, [accountID, historyVersion])
  const handleUndone = (entry: ImportHistoryEntry) => {
    setHistoryState((h) => h && {
      ...h,
      entries: h.entries.map((e) => (e.job_id === entry.job_id ? entry : e)),
    })
    // The statement is importable again, so drop any stale duplicate warning.
    setPreview((p) => (p ? { ...p, duplicate_of: undefined } : p))
    setHistoryVersion((v) => v + 1)
    onUndone?.()
  }
  // A refused undo means the history is stale (a newer import landed since it
  // loaded); refetch so the entry names the import to undo first (#637).
  const handleUndoRefused = () => setHistoryVersion((v) => v + 1)
  const historyReady = historyState?.accountID === accountID ? historyState : null

  const resetDerived = () => {
    setDuplicateBlocked(false)
    setPreview(null)
    setReview({})
    setJobID(null)
    setHeaders(null)
    setMapping({})
    setAmountShape('single')
    setFlipSign(false)
    setReviewedAck(false)
    setError(null)
  }

  const onFileChange = (f: File | null) => {
    setFile(f)
    resetDerived()
  }

  // requestMapping is what a fresh CSV preview sends: the user's manual
  // column picks (only those for the chosen amount shape) or just the sign.
  const requestMapping = (): Partial<ColumnMapping> | undefined => {
    if (!needsManualMapping) return flipSign ? { flip_sign: true } : undefined
    const base = { date: mapping.date, description: mapping.description, flip_sign: flipSign }
    return amountShape === 'single'
      ? { ...base, amount: mapping.amount }
      : { ...base, debit: mapping.debit, credit: mapping.credit }
  }

  // CSV: deterministic preview / commit. Commit re-sends the mapping the
  // server resolved for the preview, so it parses exactly what was shown.
  // override re-previews with a changed mapping (the flip-signs toggle).
  const runCSV = async (commit: boolean, override?: Partial<ColumnMapping>): Promise<boolean> => {
    if (!guard()) return false
    if (!commit && !override && needsManualMapping && !mappingComplete) {
      setError('Map the date, amount and description columns first.')
      return false
    }
    setError(null)
    setBusy(commit ? 'commit' : 'preview')
    try {
      const result = await importTransactions(Number(accountID), file!, {
        commit,
        review: commit && preview?.version ? { ...review, version: preview.version } : undefined,
        mapping: commit ? preview?.mapping : override ?? requestMapping(),
      })
      if (commit) {
        onImported(result)
        onClose()
        return true
      }
      setReview({})
      setPreview(result)
      setHeaders(null)
      return true
    } catch (err) {
      if (err instanceof ImportUnmappableError) {
        setHeaders(err.headers)
        setPreview(null)
        setError("Couldn't auto-detect columns — map them below.")
      } else {
        setError(csvErrMsg(err))
      }
      return false
    } finally {
      setBusy(false)
    }
  }

  // AI: extract+stage (the egress) → review → commit by job id.
  const runExtract = async (allowDuplicate = false) => {
    if (!guard()) return
    setError(null)
    setDuplicateBlocked(false)
    setBusy('extract')
    try {
      const result = await extractStatement(Number(accountID), file!, { allowDuplicate })
      setPreview(result)
      setJobID(result.job_id ?? null)
    } catch (err) {
      handleImportErr(err)
    } finally {
      setBusy(false)
    }
  }

  const revise = async (next: ImportReview) => {
    if (busy || !preview || !file) return
    setBusy('preview')
    setError(null)
    try {
      const result = jobID == null
        ? await importTransactions(Number(accountID), file, { mapping: preview.mapping, review: next })
        : await commitImportJob(jobID, { ...next, preview: true })
      setPreview(result)
      setReview(next)
      setReviewedAck(false)
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  const runCommitJob = async () => {
    if (jobID == null) return
    setError(null)
    setBusy('commit')
    try {
      const result = await commitImportJob(jobID, preview?.version ? { ...review, version: preview.version } : undefined)
      onImported(result)
      onClose()
    } catch (err) {
      if (err instanceof ImportError && err.code === 'IMPORT_JOB_NOT_PENDING') {
        // Another tab or a retried request already committed this preview
        // (#649): drop the stale preview and show the import in the history.
        setPreview(null)
        setJobID(null)
        setHistoryVersion((v) => v + 1)
        setError('This statement was already imported, from another tab or an earlier attempt. It’s listed in the import history below.')
        return
      }
      handleImportErr(err)
    } finally {
      setBusy(false)
    }
  }

  const guard = (): boolean => {
    if (!accountID) {
      setError('Pick an account to import into.')
      return false
    }
    if (!file) {
      setError('Choose a file.')
      return false
    }
    return true
  }

  const handleImportErr = (err: unknown) => {
    if (err instanceof ImportError && err.code === 'DUPLICATE_STATEMENT') {
      setDuplicateBlocked(true)
      setError(null)
      return
    }
    if (err instanceof ImportError && (err.code === 'AI_IMPORT_UNAVAILABLE')) {
      setError('No AI provider is configured. Add a provider key in Settings to import PDFs or photos.')
      return
    }
    if (err instanceof ImportError && err.code === 'IMPORT_EMPTY_EXTRACTION') {
      setError('No transactions could be read from this file. Try a clearer scan or a CSV export.')
      return
    }
    setError(errMsg(err))
  }

  const hasObservations = preview?.closing_balance != null || preview?.positions?.some((p) => p.effect != null) === true
  const canSave = !!preview && (preview.new_count > 0 || hasObservations || !!preview.evidence_count)
  const label = preview?.changes?.some((change) => !change.blocked) ? 'Confirm changes together'
    : !preview?.new_count && !hasObservations && preview?.evidence_count ? 'Save evidence' : undefined
  const reviewBlocksCommit = (preview?.review_count ?? 0) > 0 && !reviewedAck

  return (
    <ModalShell size="2xl" aria-labelledby="import-transactions-title">
      <div className="flex shrink-0 items-center justify-between border-b border-gray-200 px-5 py-3">
        <span id="import-transactions-title" className="text-lg font-semibold text-gray-900">Import transactions</span>
        <button type="button" onClick={onClose} aria-label="Close" className="text-gray-400 hover:text-gray-600">
          <X size={18} />
        </button>
      </div>

      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
        {error && (
          <div className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div>
        )}

        <Field label="Account">
          <select className={inputClass} value={accountID} onChange={(e) => { setAccountID(e.target.value); resetDerived() }}>
            <option value="">(choose)</option>
            {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
          </select>
        </Field>

        <Field label="File">
          <input
            type="file"
            accept=".csv,text/csv,application/pdf,image/png,image/jpeg,image/gif,image/webp"
            className="block w-full text-sm text-gray-700 file:mr-3 file:rounded-md file:border-0 file:bg-indigo-50 file:px-3 file:py-1.5 file:text-sm file:font-medium file:text-indigo-700 hover:file:bg-indigo-100"
            onChange={(e) => onFileChange(e.target.files?.[0] ?? null)}
          />
          <p className="mt-1 text-xs text-gray-500">
            CSV is parsed locally. PDF or photo statements are read by your configured AI provider. Money out should
            show as negative; if purchases come in positive, you can flip the signs before importing. Re-importing
            the same file won't create duplicates.
          </p>
        </Field>

        {/* AI consent notice — shown before the egress, until a preview exists. */}
        {mode === 'ai' && !preview && file && !duplicateBlocked && (
          <div className="rounded-md border border-indigo-200 bg-indigo-50 px-3 py-2 text-sm text-indigo-900">
            <p className="font-medium">This file will be sent to your AI provider</p>
            <p className="mt-0.5 text-indigo-800">
              Clicking <span className="font-medium">Extract with AI</span> uploads “{file.name}” to the provider you
              configured in Settings so it can read the transactions. Nothing is saved until you review and import.
            </p>
          </div>
        )}

        {needsManualMapping && headers && (
          <div className="rounded-md border border-amber-200 bg-amber-50 p-3">
            <p className="mb-2 text-sm font-medium text-amber-900">Map your columns</p>
            {headers.every((name, index) => name === `Column ${index + 1}`) && (
              <p className="mb-2 text-sm text-gray-700">Match the numbered columns from left to right in your file, then preview the first transaction.</p>
            )}
            <fieldset className="mb-2">
              <legend className="mb-1 text-xs font-medium text-gray-600">How does the file show amounts?</legend>
              <div className="flex flex-col gap-1 text-sm text-gray-800 sm:flex-row sm:gap-4">
                <label className="flex items-center gap-1.5">
                  <input type="radio" name="amount-shape" checked={amountShape === 'single'} onChange={() => setAmountShape('single')} />
                  One amount column
                </label>
                <label className="flex items-center gap-1.5">
                  <input type="radio" name="amount-shape" checked={amountShape === 'split'} onChange={() => setAmountShape('split')} />
                  Separate debit &amp; credit columns
                </label>
              </div>
            </fieldset>
            <div className={`grid grid-cols-1 gap-2 ${amountShape === 'split' ? 'sm:grid-cols-2' : 'sm:grid-cols-3'}`}>
              {FIELDS[amountShape].map((f) => (
                <Field key={f.key} label={f.label}>
                  <select
                    className={inputClass}
                    value={mapping[f.key] ?? ''}
                    onChange={(e) => setMapping((m) => ({ ...m, [f.key]: e.target.value }))}
                  >
                    <option value="">(column)</option>
                    {headers.map((h) => <option key={h} value={h}>{h}</option>)}
                  </select>
                </Field>
              ))}
            </div>
          </div>
        )}

        {duplicateBlocked && (
          <div role="alert" className="rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900">
            <p className="font-medium">You already imported this exact statement</p>
            <p className="mt-0.5">
              Nothing was sent to your AI provider. Extracting anyway uploads the file to your AI provider and would only find the same transactions as duplicates.
            </p>
            <button
              type="button"
              onClick={() => runExtract(true)}
              disabled={busy !== false}
              className="mt-2 rounded-md border border-amber-400 bg-white px-2.5 py-1 text-xs font-medium text-amber-900 hover:bg-amber-100 disabled:opacity-50"
            >
              Extract anyway
            </button>
          </div>
        )}

        {preview?.duplicate_of && (
          <div role="status" className="rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900">
            This file matches a statement already imported
            {preview.duplicate_of.file_name ? ` (“${preview.duplicate_of.file_name}”` : ''}
            {preview.duplicate_of.imported_at ? `${preview.duplicate_of.file_name ? ', ' : ' ('}${new Date(preview.duplicate_of.imported_at).toLocaleDateString()}` : ''}
            {preview.duplicate_of.file_name || preview.duplicate_of.imported_at ? ')' : ''}. Existing transactions are
            skipped, so importing again won’t create duplicates.
          </div>
        )}

        {preview && mode === 'csv' && (
          <SignCheck
            result={preview}
            currency={account?.currency}
            liability={!!account && isLiabilityType(account.account_type)}
            flipped={flipSign}
            disabled={busy !== false}
            onFlip={(flip) => {
              setFlipSign(flip)
              void runCSV(false, { ...preview.mapping, flip_sign: flip }).then((ok) => {
                if (!ok) setFlipSign(!flip)
              })
            }}
          />
        )}

        {preview && <ImportDecisions result={preview} review={review} account={account} busy={!!busy} revise={revise} />}
        {preview && <PreviewSummary result={preview} currency={account?.currency} />}
        {preview && mode === 'ai' && !preview.closing_balance &&
          ((account && isBrokerage(account)) || (preview.positions?.length ?? 0) > 0) && (
            <p className="text-sm text-gray-700">
              No separate cash balance was verified. The account total will not change your cash balance.
            </p>
          )}

        {accountID && <ImportHistoryList accountID={Number(accountID)} entries={historyReady?.entries ?? null} failed={historyReady?.failed ?? false} currency={account?.currency} onUndone={handleUndone} onRefused={handleUndoRefused} />}

        {preview && (preview.review_count ?? 0) > 0 && (
          <label className="flex items-start gap-2 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900">
            <input
              type="checkbox"
              className="mt-0.5"
              checked={reviewedAck}
              onChange={(e) => setReviewedAck(e.target.checked)}
            />
            <span>
              {preview.review_count} row{preview.review_count === 1 ? ' was' : 's were'} read with low confidence. I’ve
              reviewed the flagged rows above and want to import them.
            </span>
          </label>
        )}
      </div>

      <div className="flex shrink-0 items-center justify-between gap-2 border-t border-gray-200 px-5 py-3">
        <span className="text-xs text-gray-500">
          {preview ? `${preview.total_rows} row${preview.total_rows === 1 ? '' : 's'} read` : ''}
        </span>
        <div className="flex gap-2">
          <button type="button" onClick={onClose} className="rounded-md border border-gray-300 px-3 py-1.5 text-sm">
            Cancel
          </button>

          {mode === 'csv' ? (
            <>
              <button
                type="button"
                onClick={() => runCSV(false)}
                disabled={busy !== false || !file}
                className="rounded-md border border-indigo-300 bg-white px-3 py-1.5 text-sm font-medium text-indigo-700 hover:bg-indigo-50 disabled:opacity-50"
              >
                {busy === 'preview' ? 'Previewing…' : 'Preview'}
              </button>
              <button
                type="button"
                onClick={() => runCSV(true)}
                disabled={busy !== false || !canSave || reviewBlocksCommit}
                className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
              >
                <UploadCloud size={15} />
                {busy === 'commit' ? 'Importing…' : label ?? (preview ? `Import ${preview.new_count} new` : 'Import')}
              </button>
            </>
          ) : !preview ? (
            <button
              type="button"
              onClick={() => runExtract()}
              disabled={busy !== false || !file}
              className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
            >
              <Sparkles size={15} />
              {busy === 'extract' ? 'Extracting…' : 'Extract with AI'}
            </button>
          ) : (
            <button
              type="button"
              onClick={runCommitJob}
              disabled={busy !== false || jobID == null || !canSave || reviewBlocksCommit}
              className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
            >
              <UploadCloud size={15} />
              {busy === 'commit' ? 'Importing…' : label ?? (hasObservations ? 'Save statement' : `Import ${preview.new_count} new`)}
            </button>
          )}
        </div>
      </div>
    </ModalShell>
  )
}

// SignCheck shows a CSV preview's money in / money out totals and lets the
// user flip every amount's sign (#542). Some card exports list purchases as
// positive; imported as-is they'd count as income. On a credit card or loan,
// where most rows should be money out, a money-in majority is called out.
function SignCheck({
  result,
  currency,
  liability,
  flipped,
  disabled,
  onFlip,
}: {
  result: ImportResult
  currency?: string
  liability: boolean
  // flipped is the user's choice, shown at once while the re-preview loads;
  // the totals and warning follow the preview the server actually parsed.
  flipped: boolean
  disabled: boolean
  onFlip: (flip: boolean) => void
}) {
  let moneyIn = '0'
  let moneyOut = '0'
  let inCount = 0
  let outCount = 0
  for (const row of result.rows) {
    if (row.status === 'error' || row.symbol || row.status === 'report') continue
    if (row.amount.trim().startsWith('-')) {
      moneyOut = addDecimal(moneyOut, absDecimal(row.amount))
      outCount++
    } else {
      moneyIn = addDecimal(moneyIn, row.amount)
      inCount++
    }
  }
  const suspicious = liability && !result.mapping.flip_sign && inCount > outCount
  const split = !!(result.mapping.debit || result.mapping.credit)

  return (
    <div
      role={suspicious ? 'alert' : undefined}
      className={`rounded-md border px-3 py-2 text-sm ${suspicious ? 'border-amber-300 bg-amber-50 text-amber-900' : 'border-gray-200 bg-gray-50 text-gray-700'}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p>
          Money in <AmountDisplay amount={moneyIn} currency={currency} /> ({inCount}) · Money out{' '}
          <AmountDisplay amount={moneyOut} currency={currency} /> ({outCount})
        </p>
        <label className="flex items-center gap-1.5 text-sm font-medium">
          <input type="checkbox" checked={flipped} disabled={disabled} onChange={(e) => onFlip(e.target.checked)} />
          Flip signs
        </label>
      </div>
      {suspicious && (
        <p className="mt-1">
          Most rows are money in. On a credit card or loan, purchases should be money out. If these are purchases,
          flip the signs before importing.
        </p>
      )}
      {split && (
        <p className="mt-1 text-xs text-gray-500">
          Amounts read from {result.mapping.debit ? `“${result.mapping.debit}” as money out` : ''}
          {result.mapping.debit && result.mapping.credit ? ' and ' : ''}
          {result.mapping.credit ? `“${result.mapping.credit}” as money in` : ''}.
        </p>
      )}
    </div>
  )
}

function PreviewSummary({ result, currency }: { result: ImportResult; currency?: string }) {
  // Unreadable rows first, then low-confidence ones, then new before
  // duplicates, so the user sees what is skipped, what to review and what a
  // re-import adds (ADR-0019 §4). Every skipped row stays listed whatever its
  // line, or the user can't find it to fix the file (#639).
  const rows = useMemo(() => {
    const rank = (r: ImportResult['rows'][number]) =>
      r.status === 'error' ? 3 : r.needs_review ? 2 : r.status === 'new' ? 1 : 0
    return [...result.rows].sort((a, b) => rank(b) - rank(a))
  }, [result.rows])
  const errorRows = rows.filter((r) => r.status === 'error').length
  const sample = rows.slice(0, Math.max(12, errorRows))
  const isAI = result.source === 'pdf' || result.source === 'photo'

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap gap-2 text-xs">
        <Pill className="border-emerald-300 bg-emerald-50 text-emerald-800">{result.new_count} new</Pill>
        <Pill className="border-gray-300 bg-gray-50 text-gray-600">{result.duplicate_count} duplicate</Pill>
        {result.error_count > 0 && (
          <Pill className="border-red-300 bg-red-50 text-red-700">{result.error_count} skipped</Pill>
        )}
        {(result.review_count ?? 0) > 0 && (
          <Pill className="border-amber-300 bg-amber-50 text-amber-800">{result.review_count} needs review</Pill>
        )}
      </div>

      {result.error_count > 0 && (
        <p role="status" className="rounded-md border border-red-200 bg-white px-3 py-2 text-sm text-red-800">
          {result.error_count === 1 ? '1 row can’t be read and will be skipped' : `${result.error_count} rows can’t be read and will be skipped`}
          {' '}(listed first below). To bring {result.error_count === 1 ? 'it' : 'them'} in, fix the file and import it
          again; rows already imported won’t be duplicated.
        </p>
      )}

      {(isAI || result.reconciled != null) && <ReconcileNote result={result} currency={currency} />}

      <StatementHoldings result={result} currency={currency} />

      <div className="overflow-hidden rounded-md border border-gray-200">
        <table className="w-full text-left text-sm">
          <thead className="bg-gray-50 text-xs uppercase text-gray-500">
            <tr>
              <th className="hidden px-3 py-1.5 font-medium sm:table-cell">Date</th>
              <th className="px-2 py-1.5 font-medium sm:px-3">Description</th>
              <th className="px-2 py-1.5 text-right font-medium sm:px-3">Amount</th>
              <th className="px-2 py-1.5 font-medium sm:px-3">Status</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-gray-100">
            {sample.map((row) => {
              const dateCell = row.status === 'error' ? <span className="text-gray-400">line {row.line}</span> : <DateDisplay value={row.date} />
              return (
                <tr
                  key={row.line}
                  className={
                    row.status === 'error'
                      ? 'bg-red-50/40'
                      : row.needs_review
                        ? 'bg-amber-50/50'
                        : undefined
                  }
                >
                  <td className="hidden whitespace-nowrap px-3 py-1.5 text-gray-700 sm:table-cell">
                    {dateCell}
                  </td>
                  <td className="px-2 py-1.5 text-gray-700 [overflow-wrap:anywhere] sm:px-3">
                    {/* Phones drop the Date column so Status stays in view (#554). */}
                    <div className="text-xs text-gray-500 sm:hidden">{dateCell}</div>
                    {row.status === 'error' ? <span className="text-red-600">{row.error}</span> : row.description || <span className="text-gray-400">—</span>}
                  </td>
                  <td className="whitespace-nowrap px-2 py-1.5 text-right sm:px-3">
                    {row.status === 'error' ? '' : row.symbol ? <>{row.amount} {row.symbol}{row.cash && <><br />{row.cash} {currency}</>}</> : <AmountDisplay amount={row.amount} currency={currency} signed />}
                  </td>
                  <td className="px-2 py-1.5 sm:px-3">
                    <div className="flex items-center gap-1.5">
                      <StatusTag status={row.status} />
                      {row.needs_review && row.status !== 'error' && (
                        <span title={`low confidence: ${(row.confidence * 100).toFixed(0)}%`} className="text-amber-600">
                          <AlertTriangle size={13} />
                        </span>
                      )}
                    </div>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {rows.length > sample.length && (
        <p className="text-xs text-gray-500">Showing first {sample.length} of {rows.length} rows.</p>
      )}
    </div>
  )
}

// Only a first difference can be posted as an opening during import.
// money=true renders the adjustment as an amount in the account currency (the
// closing balance); otherwise it is a share/unit quantity delta (a position).
function describeEffect(effect: ReconcileEffect, money?: { currency?: string }): ReactNode {
  if (Number(effect.adjustment) === 0) return 'Already matches your ledger — nothing to write'
  const label = effect.kind === 'opening_balance' ? 'Opening balance' : 'Difference for review (no entry)'
  if (money) {
    return (
      <>
        {label} <AmountDisplay amount={effect.adjustment} currency={money.currency} signed />
      </>
    )
  }
  return `${label} ${Number(effect.adjustment) > 0 ? '+' : ''}${effect.adjustment}`
}

function effectCell(p: NonNullable<ImportResult['positions']>[number]) {
  if (p.error) return <span className="text-red-600">{p.error} — skipped</span>
  return p.effect ? describeEffect(p.effect) : ''
}

// StatementHoldings previews the brokerage positions and closing balance the
// statement reported, with the opening or difference for review (#375).
function StatementHoldings({ result, currency }: { result: ImportResult; currency?: string }) {
  const positions = result.positions ?? []
  const balance = result.closing_balance
  if (positions.length === 0 && !balance) return null
  return (
    <section aria-label="Statement holdings" className="space-y-2 rounded-md border border-gray-200 p-3">
      <h3 className="text-sm font-medium text-gray-800">Holdings &amp; balance from this statement</h3>
      {balance && (
        <p className="text-sm text-gray-700">
          Closing balance <AmountDisplay amount={balance.reported} currency={currency} signed /> as of{' '}
          <DateDisplay value={balance.as_of} /> —{' '}
          <span className="text-gray-500">{describeEffect(balance.effect, { currency })}</span>
        </p>
      )}
      {positions.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-xs uppercase text-gray-500">
              <tr>
                <th className="py-1 pr-3 font-medium">Holding</th>
                <th className="hidden py-1 pr-3 text-right font-medium sm:table-cell">Quantity</th>
                <th className="hidden py-1 font-medium sm:table-cell">Ledger effect</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-gray-100">
              {positions.map((p) => (
                <tr key={p.line} className={p.error ? 'bg-red-50/40' : p.needs_review ? 'bg-amber-50/50' : undefined}>
                  <td className="py-1 pr-3 text-gray-700">
                    <span className="font-medium">{p.symbol}</span>
                    {p.asset_status === 'new' && (
                      <span className="ml-2 whitespace-nowrap rounded border border-blue-300 bg-blue-50 px-1.5 py-0.5 text-xs text-blue-800">
                        new asset
                      </span>
                    )}
                    {p.needs_review && !p.error && (
                      <span title={`low confidence: ${(p.confidence * 100).toFixed(0)}%`} className="ml-1.5 text-amber-600">
                        <AlertTriangle size={13} className="inline" />
                      </span>
                    )}
                    <div className="mt-0.5 break-all text-xs text-gray-500 sm:hidden">
                      {!p.error && <span className="tabular-nums text-gray-700">Qty {p.quantity} · </span>}
                      {effectCell(p)}
                    </div>
                  </td>
                  <td className="hidden whitespace-nowrap py-1 pr-3 text-right tabular-nums text-gray-700 sm:table-cell">
                    {p.error ? '' : p.quantity}
                  </td>
                  <td className="hidden py-1 text-gray-500 sm:table-cell">{effectCell(p)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

// ReconcileNote shows whether the extracted row sum matched a statement total —
// a cross-check on AI extraction (ADR-0019 §3).
function ReconcileNote({ result, currency }: { result: ImportResult; currency?: string }) {
  if (result.reconciled == null) {
    return (
      <p className="text-xs text-gray-500">
        No statement total detected to cross-check — review the rows carefully.
      </p>
    )
  }
  if (result.reconciled) {
    return (
      <p className="text-xs text-emerald-700">
        ✓ Row total{result.row_sum ? ' ' : ''}
        {result.row_sum && <AmountDisplay amount={result.row_sum} currency={currency} signed />} matches the statement
        total.
      </p>
    )
  }
  return (
    <p className="flex items-center gap-1.5 text-xs text-amber-700">
      <AlertTriangle size={13} /> Row total
      {result.row_sum && <> <AmountDisplay amount={result.row_sum} currency={currency} signed /> </>}
      didn’t match the statement total{result.doc_totals && result.doc_totals.length > 0 ? ` (${result.doc_totals.join(', ')})` : ''} — review before importing.
    </p>
  )
}

// ImportHistoryList is the per-account audit of committed imports (#376): what
// was imported when, row outcomes, and whether it reconciled to the statement's
// own total. A mismatch is called out in amber, never buried.
function ImportHistoryList({
  accountID,
  entries,
  failed,
  currency,
  onUndone,
  onRefused,
}: {
  accountID: number
  entries: ImportHistoryEntry[] | null
  failed: boolean
  currency?: string
  onUndone: (entry: ImportHistoryEntry) => void
  onRefused: () => void
}) {
  // Inline two-step undo: one entry at a time is "confirming"; errors stay on
  // the entry that failed so the user can retry.
  const [confirming, setConfirming] = useState<number | null>(null)
  const [undoing, setUndoing] = useState<number | null>(null)
  const [undoError, setUndoError] = useState<{ jobID: number; message: string } | null>(null)
  const [impact, setImpact] = useState<ImportHistoryEntry>()
  const undo = async (jobID: number, preview = false) => {
    setUndoing(jobID)
    setUndoError(null)
    try {
      if (preview) {
        setImpact(await undoImport(accountID, jobID, { preview: true }))
        setConfirming(jobID)
        return
      }
      onUndone(await undoImport(accountID, jobID, impact?.job_id === jobID ? { version: impact.version } : undefined))
      setImpact(undefined)
      setConfirming(null)
    } catch (err) {
      setUndoError({ jobID, message: undoErrMsg(err) })
      if (isNotUndoable(err)) {
        setConfirming(null)
        onRefused()
      }
    } finally {
      setUndoing(null)
    }
  }
  if (entries === null) {
    return <p className="text-xs text-gray-500">Loading import history…</p>
  }
  if (failed) {
    return <p className="text-xs text-red-600">Couldn’t load import history. Imports still work.</p>
  }
  if (entries.length === 0) {
    return <p className="text-xs text-gray-500">No imports into this account yet.</p>
  }
  return (
    <section aria-label="Import history">
      <h3 className="mb-1 text-xs font-medium uppercase text-gray-500">Previous imports</h3>
      <ul className="divide-y divide-gray-100 rounded-md border border-gray-200 text-sm">
        {entries.map((e) => (
          <li key={e.job_id} className="px-3 py-2">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <span className="font-medium text-gray-800 break-all">{e.file_name || `${e.source.toUpperCase()} import`}</span>
              <span className="text-xs text-gray-500">{new Date(e.imported_at).toLocaleDateString()}</span>
            </div>
            <div className="mt-0.5 text-xs text-gray-600">
              {e.rows_imported} imported · {e.rows_duplicate} duplicate
              {e.rows_error > 0 && <span className="text-red-600"> · {e.rows_error} error</span>}
            </div>
            {e.undone_at ? (
              <p className="mt-0.5 text-xs text-gray-500">
                Undone {new Date(e.undone_at).toLocaleDateString()} — {e.rows_undone ?? 0} transaction{e.rows_undone === 1 ? '' : 's'} removed.
                You can import this statement again.
              </p>
            ) : e.can_undo ? (
              confirming === e.job_id ? (
                <div className="mt-1 flex flex-wrap items-center gap-2 text-xs">
                  <span className="text-gray-700">Remove this file’s evidence and {impact?.rows_undone ?? (impact ? 0 : e.rows_imported)} transactions? {impact?.preserved ?? 0} edited or otherwise supported entries will stay.</span>
                  {impact && <OpeningEffects changes={impact.changes} />}
                  <button
                    type="button"
                    onClick={() => void undo(e.job_id)}
                    disabled={undoing === e.job_id}
                    className="rounded border border-red-300 bg-red-50 px-2 py-1 font-medium text-red-700 disabled:opacity-50"
                  >
                    {undoing === e.job_id ? 'Removing…' : 'Yes, undo import'}
                  </button>
                  <button
                    type="button"
                    onClick={() => { setConfirming(null); setUndoError(null) }}
                    disabled={undoing === e.job_id}
                    className="rounded border border-gray-300 px-2 py-1 text-gray-700"
                  >
                    Keep
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={undoing != null}
                  onClick={() => {
                    setImpact(undefined)
                    setUndoError(null)
                    if (e.preview_available) void undo(e.job_id, true)
                    else setConfirming(e.job_id)
                  }}
                  className="mt-1 rounded border border-gray-300 px-2 py-1 text-xs text-gray-700 hover:bg-gray-50"
                >
                  Undo import
                </button>
              )
            ) : e.undo_blocked_by ? (
              <BlockedUndoNote blocker={entries.find((b) => b.job_id === e.undo_blocked_by)} />
            ) : e.rows_imported > 0 ? (
              <p className="mt-0.5 text-xs text-gray-500">Imported before undo was available, so it can’t be undone here.</p>
            ) : null}
            {undoError?.jobID === e.job_id && (
              <p role="alert" className="mt-1 text-xs text-red-600">Couldn’t undo: {undoError.message}</p>
            )}
            {e.reconciled === true && <p className="mt-0.5 text-xs text-emerald-700">✓ Matched statement total</p>}
            {e.reconciled === false && (
              <p className="mt-0.5 flex items-start gap-1 text-xs font-medium text-amber-700">
                <AlertTriangle size={12} className="mt-0.5 shrink-0" />
                <span>
                  Didn’t match statement total
                  {e.difference ? <> — off by <AmountDisplay amount={e.difference} currency={currency} /></> : null}
                </span>
              </p>
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}

// BlockedUndoNote explains, before any click, why an older statement can't be
// undone yet: a newer import set the account's balance after it (#489, #522).
function BlockedUndoNote({ blocker }: { blocker?: ImportHistoryEntry }) {
  const name = blocker ? (blocker.file_name || `${blocker.source.toUpperCase()} import`) : 'the newer import'
  return (
    <p className="mt-0.5 text-xs text-gray-600">
      To undo this one, first undo{' '}
      <span className="font-medium text-gray-800 break-words">{blocker ? `“${name}”` : name}</span>
      {blocker && <> ({new Date(blocker.imported_at).toLocaleDateString()})</>} — it set this account’s balance
      after this statement.
    </p>
  )
}

function StatusTag({ status }: { status: ImportResult['rows'][number]['status'] }) {
  const styles: Record<string, string> = {
    review: 'border-amber-300 bg-amber-50 text-amber-900',
    report: 'border-blue-200 bg-blue-50 text-blue-800',
    new: 'border-emerald-300 bg-emerald-50 text-emerald-800',
    duplicate: 'border-gray-300 bg-gray-50 text-gray-500',
    error: 'border-red-300 bg-red-50 text-red-700',
  }
  return <span className={`rounded-full border px-2 py-0.5 text-xs font-medium ${styles[status]}`}>{status === 'error' ? 'skipped' : status}</span>
}

function Pill({ children, className }: { children: ReactNode; className: string }) {
  return <span className={`rounded-full border px-2.5 py-0.5 font-medium ${className}`}>{children}</span>
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="block">
      <span className="mb-1 block text-xs font-medium text-gray-600">{label}</span>
      {children}
    </label>
  )
}

const inputClass = 'w-full rounded border border-gray-300 px-2 py-1 text-sm'

// undoErrMsg keeps a refused undo in plain language; the server's message for
// IMPORT_NOT_UNDOABLE chains internal reasons.
// The history refetches on that refusal, so the entry's blocked note names the
// newer import (#637).
function undoErrMsg(err: unknown): string {
  if (isNotUndoable(err)) {
    return 'a newer import into this account has to be undone first.'
  }
  return errMsg(err)
}

function isNotUndoable(err: unknown): boolean {
  const body = (err as { response?: { data?: { code?: string } } })?.response?.data
  return body?.code === 'IMPORT_NOT_UNDOABLE'
}

// csvErrMsg turns a whole-file CSV failure into plain language with a next
// step; the parser's own text ("file is empty", "read header: …") is not
// written for the user (#639).
function csvErrMsg(err: unknown): string {
  const code = (err as { response?: { data?: { code?: string } } })?.response?.data?.code
  if (code === 'IMPORT_EMPTY') return 'This file has no transactions in it. Check you exported the right statement, then choose it again.'
  if (code === 'IMPORT_PARSE_ERROR') return 'This file couldn’t be read as a CSV. Export the statement from your bank as CSV, then choose it again.'
  return errMsg(err)
}

function errMsg(err: unknown): string {
  const body = (err as { response?: { data?: { error?: string } } })?.response?.data
  if (body?.error) return body.error
  if (err instanceof Error) return err.message
  return 'Import failed.'
}
