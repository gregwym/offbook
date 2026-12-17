import { isBrokerage } from '../lib/accountActions'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { AlertTriangle, Sparkles, UploadCloud, X } from 'lucide-react'
import { AmountDisplay } from './AmountDisplay'
import { DateDisplay } from './DateDisplay'
import {
  ImportError,
  ImportUnmappableError,
  commitImportJob,
  discardImportJob,
  extractStatement,
  getImportJob,
  importTransactions,
  listImportActivity,
  undoImport,
} from '../api/transactions'
import { getGlobalAISettings } from '../api/aiSettings'
import { listCategories } from '../api/categories'
import { absDecimal, addDecimal } from '../lib/decimal'
import { isLiabilityType, type Account } from '../types/account'
import type { ColumnMapping, ImportHistoryEntry, ImportJob, ImportResult, ImportRowCategories, PriorImport, ReconcileEffect } from '../types/transaction'
import type { GlobalAISettings, GlobalAIUseCase } from '../types/aiSettings'
import { ImportDecisions, OpeningEffects } from './ImportDecisions'
import type { ImportReview } from '../types/transaction'
import { CategoryPicker, type PickerCategory } from './CategoryPicker'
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

function isNativePdfTarget(file: File, target: GlobalAIUseCase): boolean {
  const isPdf = file.type === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf')
  if (!isPdf) return false
  if (target.protocol === 'claude') return true
  return target.protocol === 'openai' && target.host === 'api.openai.com'
}

function documentScopeSentence(file: File, target: GlobalAIUseCase): string {
  const host = target.host || 'the configured host'
  const isPdf = file.type === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf')
  if (isPdf && isNativePdfTarget(file, target)) {
    return `The entire original PDF will be sent to ${host}. It may contain names, addresses, account numbers, transactions and hidden metadata. Nothing is posted to your ledger yet.`
  }
  if (isPdf) {
    return `All pages and readable text will be sent to ${host}. This may include names, addresses, account numbers and transactions. Nothing is posted to your ledger yet.`
  }
  return `The entire original photo will be sent to ${host}. It may contain names, addresses, account numbers and transactions. Nothing is posted to your ledger yet.`
}

// The original bytes stay only in this browser tab's memory (never in the
// shared database or sent again). A reopened preview without them asks for the
// local original and verifies its content fingerprint before showing it.
const retainedOriginals = new Map<string, File>()

async function hashFileHex(file: File): Promise<string | null> {
  if (!globalThis.crypto?.subtle) return null
  try {
    const digest = await globalThis.crypto.subtle.digest('SHA-256', await file.arrayBuffer())
    return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('')
  } catch {
    return null
  }
}

function jobFailureMessage(job: ImportJob): string {
  const message = job.error_message || 'The extraction did not finish. Nothing was posted to your ledger.'
  switch (job.error_code) {
    case 'unauthorized':
      return `${message} Ask an administrator to update the connection in Settings.`
    case 'not_configured':
      return 'Statement extraction is not configured. Ask an instance administrator to choose a connection in Settings.'
    case 'timeout':
    case 'unavailable':
    case 'interrupted':
      return `${message} No automatic retry was made.`
    case 'page_missing':
    case 'account_mismatch':
    case 'currency_mismatch':
    case 'unbalanced':
    case 'incomplete':
    case 'empty':
    case 'encrypted':
    case 'invalid_file':
    case 'unsupported':
    case 'rejected':
    case 'file_too_large':
      return message
    default:
      return message
  }
}

// ImportTransactionsModal drives statement import. CSV remains deterministic.
// PDF/photo extraction shows the real global destination and document scope,
// starts one job after an explicit Send & preview click, and stages a preview
// that can be resumed, reviewed, committed, discarded or undone.
export function ImportTransactionsModal({ accounts, initialAccountID, onClose, onImported, onUndone }: Props) {
  const [accountID, setAccountID] = useState<string>(initialAccountID ? String(initialAccountID) : '')
  const [file, setFile] = useState<File | null>(null)
  const [preview, setPreview] = useState<ImportResult | null>(null)
  const [review, setReview] = useState<ImportReview>({})
  const [rowCategories, setRowCategories] = useState<ImportRowCategories>({})
  const [categories, setCategories] = useState<PickerCategory[]>([])
  const [jobID, setJobID] = useState<number | null>(null)
  const [job, setJob] = useState<ImportJob | null>(null)
  const [startPhase, setStartPhase] = useState<null | 'uploading' | 'extracting' | 'checking' | 'failed'>(null)
  const [busy, setBusy] = useState<false | 'preview' | 'extract' | 'commit' | 'discard'>(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [reviewedAck, setReviewedAck] = useState(false)
  const [duplicateBlocked, setDuplicateBlocked] = useState(false)
  const [duplicateInfo, setDuplicateInfo] = useState<PriorImport | null>(null)
  const [historyVersion, setHistoryVersion] = useState(0)
  const [historyState, setHistoryState] = useState<{
    accountID: string
    entries: ImportHistoryEntry[]
    active: ImportJob[]
    failed: boolean
  } | null>(null)
  const [aiSettings, setAiSettings] = useState<GlobalAISettings | null>(null)
  const [aiSettingsLoading, setAiSettingsLoading] = useState(true)
  const [aiSettingsError, setAiSettingsError] = useState<string | null>(null)
  const [viewerFile, setViewerFile] = useState<{ file: File; hash: string } | null>(null)
  const [originalURL, setOriginalURL] = useState<string | null>(null)
  const [evidenceError, setEvidenceError] = useState<string | null>(null)
  const historyRef = useRef<HTMLElement | null>(null)
  const [headers, setHeaders] = useState<string[] | null>(null)
  const [mapping, setMapping] = useState<Partial<ColumnMapping>>({})
  const [amountShape, setAmountShape] = useState<AmountShape>('single')
  const [flipSign, setFlipSign] = useState(false)

  const account = useMemo(
    () => accounts.find((a) => String(a.id) === accountID),
    [accounts, accountID],
  )
  const mode: 'csv' | 'ai' = preview
    ? (preview.source === 'pdf' || preview.source === 'photo' ? 'ai' : 'csv')
    : (file ? fileMode(file) : 'csv')
  const needsManualMapping = headers !== null
  const mappingComplete =
    !!mapping.date && !!mapping.description &&
    (amountShape === 'single' ? !!mapping.amount : !!mapping.debit || !!mapping.credit)

  const loadAISettings = useCallback(() => {
    return getGlobalAISettings()
      .then((v) => {
        setAiSettings(v)
        setAiSettingsError(null)
      })
      .catch(() => {
        setAiSettingsError('Could not load the AI destination. Nothing can be sent until it is available.')
      })
      .finally(() => setAiSettingsLoading(false))
  }, [])

  useEffect(() => { void loadAISettings() }, [loadAISettings])

  useEffect(() => {
    let cancelled = false
    listCategories()
      .then((list) => {
        if (!cancelled) setCategories(list.map((c) => ({ id: c.id, name: c.name, parent_id: c.parent_id })))
      })
      .catch(() => { /* category choices stay unavailable; entry still works */ })
    return () => { cancelled = true }
  }, [])

  const extractionTarget = aiSettings?.use_cases.find((u) => u.key === 'statement_extraction' && u.enabled)

  useEffect(() => {
    if (!accountID) return
    let cancelled = false
    listImportActivity(Number(accountID))
      .then(({ entries, active }) => { if (!cancelled) setHistoryState({ accountID, entries, active, failed: false }) })
      .catch(() => { if (!cancelled) setHistoryState({ accountID, entries: [], active: [], failed: true }) })
    return () => { cancelled = true }
  }, [accountID, historyVersion])

  const handleUndone = (entry: ImportHistoryEntry) => {
    setHistoryState((h) => h && {
      ...h,
      entries: h.entries.map((e) => (e.job_id === entry.job_id ? entry : e)),
    })
    setPreview((p) => (p ? { ...p, duplicate_of: undefined } : p))
    setHistoryVersion((v) => v + 1)
    onUndone?.()
  }
  const handleUndoRefused = () => setHistoryVersion((v) => v + 1)
  const historyReady = historyState?.accountID === accountID ? historyState : null

  const resetDerived = () => {
    setDuplicateBlocked(false)
    setDuplicateInfo(null)
    setPreview(null)
    setReview({})
    setRowCategories({})
    setJobID(null)
    setJob(null)
    setStartPhase(null)
    setHeaders(null)
    setMapping({})
    setAmountShape('single')
    setFlipSign(false)
    setReviewedAck(false)
    setError(null)
    setNotice(null)
    setViewerFile(null)
  }

  const onFileChange = (f: File | null) => {
    setFile(f)
    resetDerived()
    setEvidenceError(null)
    setViewerFile(null)
    if (f) {
      void hashFileHex(f).then((hash) => {
        if (hash) {
          retainedOriginals.set(hash, f)
          setViewerFile({ file: f, hash })
        }
      })
    }
  }

  // Resolve local original bytes by the job fingerprint; create an object URL
  // for the browser's own viewer and revoke it when the preview changes.
  useEffect(() => {
    const hash = preview && mode === 'ai' ? job?.content_hash : undefined
    const file = hash ? (viewerFile?.hash === hash ? viewerFile.file : retainedOriginals.get(hash)) : undefined
    let url: string | null = null
    if (hash && file && typeof URL.createObjectURL === 'function') {
      try { url = URL.createObjectURL(file) } catch { url = null }
    }
    void Promise.resolve().then(() => setOriginalURL(url))
    return () => {
      if (url && typeof URL.revokeObjectURL === 'function') URL.revokeObjectURL(url)
    }
  }, [preview, mode, job?.content_hash, viewerFile])

  const chooseLocalOriginal = async (f: File | null) => {
    const expected = job?.content_hash
    setEvidenceError(null)
    if (!f || !expected) return
    const hash = await hashFileHex(f)
    if (!hash || hash !== expected) {
      setEvidenceError('That file does not match this preview’s content fingerprint. Nothing was opened and nothing was sent to the model.')
      return
    }
    retainedOriginals.set(hash, f)
    setViewerFile({ file: f, hash })
  }

  const requestMapping = (): Partial<ColumnMapping> | undefined => {
    if (!needsManualMapping) return flipSign ? { flip_sign: true } : undefined
    const base = { date: mapping.date, description: mapping.description, flip_sign: flipSign }
    return amountShape === 'single'
      ? { ...base, amount: mapping.amount }
      : { ...base, debit: mapping.debit, credit: mapping.credit }
  }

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
        rowCategories: commit ? rowCategories : undefined,
      })
      if (commit) {
        onImported(result)
        onClose()
        return true
      }
      setReview({})
      setRowCategories({})
      setPreview(result)
      setHeaders(null)
      return true
    } catch (err) {
      if (err instanceof ImportUnmappableError) {
        setHeaders(err.headers)
        setPreview(null)
        setRowCategories({})
        setError("Couldn't auto-detect columns — map them below.")
      } else {
        setError(csvErrMsg(err))
      }
      return false
    } finally {
      setBusy(false)
    }
  }

  // Start one extraction job only after the explicit Send & preview click.
  // The consent request binds the exact config version shown in the target card.
  const runExtract = async (allowDuplicate = false) => {
    if (!guard()) return
    const chosenFile = file
    if (!chosenFile) return
    if (!aiSettings || !extractionTarget) {
      setError('Statement extraction is not configured. CSV import is still available.')
      return
    }
    setError(null)
    setNotice(null)
    setDuplicateBlocked(false)
    setDuplicateInfo(null)
    setPreview(null)
    setJobID(null)
    setJob(null)
    setReview({})
    setRowCategories({})
    setReviewedAck(false)
    setStartPhase('uploading')
    setBusy('extract')
    try {
      const started = await extractStatement(Number(accountID), chosenFile, {
        configVersion: aiSettings.version,
        consent: true,
        allowDuplicate,
      })
      setJobID(started.id)
      setJob(started)
      if (started.status === 'extracted' && started.preview) {
        setPreview(started.preview)
        setStartPhase(null)
        setHistoryVersion((v) => v + 1)
      } else if (started.status === 'failed') {
        setStartPhase('failed')
        setError(jobFailureMessage(started))
        setHistoryVersion((v) => v + 1)
      } else {
        setStartPhase(started.phase === 'checking' ? 'checking' : 'extracting')
      }
    } catch (err) {
      if (err instanceof ImportError && err.code === 'DUPLICATE_STATEMENT') {
        const info = (err.data as { prior?: PriorImport } | undefined)?.prior ?? null
        setDuplicateInfo(info)
        setDuplicateBlocked(true)
        setStartPhase(null)
        setError(null)
      } else if (err instanceof ImportError && err.code === 'AI_TARGET_CHANGED') {
        await loadAISettings()
        setStartPhase(null)
        setError('AI settings changed before sending. Nothing was sent; review the updated destination and click Send & preview again.')
      } else if (err instanceof ImportError && err.code === 'AI_IMPORT_UNAVAILABLE') {
        await loadAISettings()
        setStartPhase(null)
        setError('Statement extraction is not configured. Ask an instance administrator, or choose a CSV file.')
      } else {
        setStartPhase(null)
        handleImportErr(err)
      }
    } finally {
      setBusy(false)
    }
  }

  // Poll only while this dialog is open and the job is processing. No progress
  // percentage is invented and polling never triggers another provider call.
  const pollingID = job?.status === 'processing' ? job.id : null
  useEffect(() => {
    if (pollingID == null) return
    let live = true
    let timer: number | undefined
    const tick = async () => {
      try {
        const next = await getImportJob(pollingID)
        if (!live) return
        setJob(next)
        if (next.status === 'extracted' && next.preview) {
          setPreview(next.preview)
          setJobID(next.id)
          setStartPhase(null)
          setBusy(false)
          setHistoryVersion((v) => v + 1)
          return
        }
        if (next.status === 'failed') {
          if (next.error_code === 'target_changed') void loadAISettings()
          setStartPhase('failed')
          setBusy(false)
          setError(jobFailureMessage(next))
          setHistoryVersion((v) => v + 1)
          return
        }
        setStartPhase(next.phase === 'checking' ? 'checking' : 'extracting')
        timer = window.setTimeout(() => void tick(), 1000)
      } catch {
        if (!live) return
        // A transient read error does not resend the file; keep reading the
        // same job. Closing the modal stops these reads.
        timer = window.setTimeout(() => void tick(), 2000)
      }
    }
    timer = window.setTimeout(() => void tick(), 350)
    return () => {
      live = false
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [pollingID, loadAISettings])

  const resumeJob = (active: ImportJob) => {
    setError(null)
    setNotice(null)
    setDuplicateBlocked(false)
    setDuplicateInfo(null)
    setJob(active)
    setJobID(active.id)
    if (active.account_id) setAccountID(String(active.account_id))
    setPreview(active.preview ?? null)
    setReview({})
    setRowCategories({})
    setReviewedAck(false)
    setStartPhase(active.status === 'processing' ? (active.phase === 'checking' ? 'checking' : 'extracting') : null)
  }

  const revise = async (next: ImportReview, nextRowCategories?: ImportRowCategories): Promise<boolean> => {
    if (busy || !preview || (jobID == null && !file) || job?.status === 'processing') return false
    const selections = nextRowCategories ?? rowCategories
    setBusy('preview')
    setError(null)
    try {
      const result = jobID == null
        ? await importTransactions(Number(accountID), file!, { mapping: preview.mapping, review: next, rowCategories: selections })
        : await commitImportJob(jobID, { ...next, preview: true }, selections)
      setPreview(result)
      setReview(next)
      setRowCategories(selections)
      setReviewedAck(false)
      return true
    } catch (err) {
      setError(errMsg(err))
      return false
    } finally {
      setBusy(false)
    }
  }

  const chooseRowCategory = (rowKey: string, value: string) => {
    if (!value) return
    const previous = rowCategories
    const next = { ...rowCategories, [rowKey]: Number(value) }
    setRowCategories(next)
    void revise(review, next).then((ok) => { if (!ok) setRowCategories(previous) })
  }

  const runCommitJob = async () => {
    if (jobID == null) return
    setError(null)
    setBusy('commit')
    try {
      const result = await commitImportJob(jobID, {
        ...review,
        ...(preview?.version ? { version: preview.version } : {}),
        reviewed: reviewedAck,
      }, rowCategories)
      onImported(result)
      onClose()
    } catch (err) {
      if (err instanceof ImportError && err.code === 'IMPORT_JOB_NOT_PENDING') {
        setPreview(null)
        setJobID(null)
        setJob(null)
        setHistoryVersion((v) => v + 1)
        setError('This statement was already imported, from another tab or an earlier attempt. It’s listed in the import history below.')
        return
      }
      if (err instanceof ImportError && (err.code === 'REVIEW_CHANGED' || err.code === 'DIFFERENCE_CHANGED') && jobID != null) {
        try {
          const refreshed = await getImportJob(jobID)
          if (refreshed.preview) setPreview(refreshed.preview)
          setReview({})
          setRowCategories({})
          setReviewedAck(false)
          setError('The ledger changed after this preview was read. We recalculated it without calling the model; review the differences and confirm again.')
          return
        } catch {
          // Fall through to the normal visible error; the preview stays open
          // and nothing was committed.
        }
      }
      handleImportErr(err)
    } finally {
      setBusy(false)
    }
  }

  const discardPreview = async () => {
    if (jobID == null) return
    setBusy('discard')
    setError(null)
    try {
      await discardImportJob(jobID)
      setPreview(null)
      setJob(null)
      setJobID(null)
      setReview({})
      setRowCategories({})
      setReviewedAck(false)
      setStartPhase(null)
      setNotice('Preview discarded. Nothing was posted to your ledger.')
      setHistoryVersion((v) => v + 1)
    } catch (err) {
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
      const info = (err.data as { prior?: PriorImport } | undefined)?.prior ?? null
      setDuplicateInfo(info)
      setDuplicateBlocked(true)
      setError(null)
      return
    }
    if (err instanceof ImportError && err.code === 'AI_IMPORT_UNAVAILABLE') {
      setError('Statement extraction is not configured. Ask an instance administrator, or choose a CSV file.')
      return
    }
    if (err instanceof ImportError && err.code === 'FILE_TOO_LARGE') {
      setError('This upload is over the 16 MiB whole-request limit. Nothing was sent to the AI service. Choose a smaller file or a CSV export.')
      return
    }
    if (err instanceof ImportError && err.code === 'IMPORT_EMPTY_EXTRACTION') {
      setError('No transactions could be read from this file. Try a clearer scan or a CSV export.')
      return
    }
    if (err instanceof ImportError && ['UNSUPPORTED_MEDIA_TYPE', 'IMPORT_UNSUPPORTED_TYPE'].includes(err.code)) {
      setError('The selected model does not support this file. Ask an administrator to choose a compatible connection or model; no other service was tried.')
      return
    }
    setError(errMsg(err))
  }

  const activeJobProcessing = job?.status === 'processing'
  const working = busy !== false || activeJobProcessing
  const closingUpload = busy === 'extract' && startPhase === 'uploading' && jobID == null
  const requestClose = () => { if (!closingUpload) onClose() }
  const statementIssues = (preview?.statement?.issues ?? []).filter((i) => i.severity === 'blocking')
  const blockingIssues = [
    ...statementIssues.map((i) => i.message),
    ...(preview && mode === 'ai' && preview.reconciled === false ? ['The row total does not match a statement total; resolve the statement before importing.'] : []),
    ...(preview && mode === 'ai' && preview.error_count > 0 ? [`${preview.error_count} row${preview.error_count === 1 ? '' : 's'} could not be read. Fix the source before importing.`] : []),
  ]
  const hasObservations = preview?.closing_balance != null || preview?.positions?.some((p) => p.effect != null) === true
  const canSave = !!preview && (preview.new_count > 0 || hasObservations || !!preview.evidence_count)
  const label = preview?.changes?.some((change) => !change.blocked) ? 'Confirm changes together'
    : !preview?.new_count && !hasObservations && preview?.evidence_count ? 'Save evidence' : undefined
  const warningIssues = (preview?.statement?.issues ?? []).filter((i) => i.severity === 'warning')
  const needsAck = (preview?.review_count ?? 0) > 0 || (mode === 'ai' && warningIssues.length > 0)
  const reviewBlocksCommit = needsAck && !reviewedAck
  const pendingCategoryRows = preview?.rows.some((r) => r.status === 'new' && r.card_credit?.needs_category) ?? false
  const showJobStatus = startPhase !== null && !preview
  const phaseLabel = startPhase === 'uploading' ? 'Uploading' : startPhase === 'checking' ? 'Checking' : startPhase === 'failed' ? 'Failed' : 'Extracting'


  return (
    <ModalShell size="2xl" aria-labelledby="import-transactions-title">
      <div className="flex shrink-0 items-center justify-between border-b border-gray-200 px-5 py-3">
        <span id="import-transactions-title" className="text-lg font-semibold text-gray-900">Import transactions</span>
        <button type="button" onClick={requestClose} disabled={closingUpload} aria-label="Close" className="text-gray-400 hover:text-gray-600 disabled:opacity-40">
          <X size={18} />
        </button>
      </div>

      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
        {error && (
          <div role="alert" className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
            {error}
            {error.toLowerCase().includes('administrator') && (
              <> <Link to="/settings" onClick={requestClose} className="font-medium underline">Open AI settings</Link></>
            )}
          </div>
        )}
        {notice && (
          <div role="status" className="rounded-md border border-emerald-200 bg-emerald-50 px-3 py-2 text-sm text-emerald-900">{notice}</div>
        )}

        <Field label="Account">
          <select
            className={inputClass}
            value={accountID}
            disabled={working || closingUpload}
            onChange={(e) => {
              setAccountID(e.target.value)
              setFile(null)
              resetDerived()
            }}
          >
            <option value="">(choose an account first)</option>
            {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
          </select>
          {!accountID && <p className="mt-1 text-xs text-gray-500">Choose the destination account before selecting a file.</p>}
        </Field>

        <Field
          label="File"
          after={
            <p id="import-file-hint" className="mt-1 text-xs text-gray-500">
              CSV uses the existing column mapping. PDF and photos leave this app only after your explicit click below.
            </p>
          }
        >
          <input
            type="file"
            aria-describedby="import-file-hint"
            disabled={!accountID || working}
            accept=".csv,text/csv,application/pdf,image/png,image/jpeg,image/gif,image/webp"
            className="block w-full text-sm text-gray-700 file:mr-3 file:rounded-md file:border-0 file:bg-indigo-50 file:px-3 file:py-1.5 file:text-sm file:font-medium file:text-indigo-700 hover:file:bg-indigo-100 disabled:opacity-50"
            onChange={(e) => onFileChange(e.target.files?.[0] ?? null)}
          />
        </Field>

        {mode === 'ai' && !preview && file && !duplicateBlocked && (
          aiSettingsLoading ? (
            <p className="rounded-md border border-gray-200 bg-gray-50 px-3 py-2 text-sm text-gray-600">Checking the statement extraction destination…</p>
          ) : aiSettingsError ? (
            <div role="alert" className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">{aiSettingsError}</div>
          ) : extractionTarget && aiSettings ? (
            <section aria-label="Destination and document scope" className="space-y-2 rounded-md border border-indigo-200 bg-indigo-50 px-3 py-3 text-sm text-indigo-950">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div>
                  <p className="font-medium">Send to this destination</p>
                  <p className="text-indigo-900">{account?.name ?? 'Selected account'} · “{file.name}” · {Math.max(1, Math.round(file.size / 1024))} KB</p>
                </div>
                <span className="rounded border border-indigo-300 bg-white/70 px-2 py-0.5 text-xs">
                  PDF or photo · {isNativePdfTarget(file, extractionTarget) ? 'original PDF' : file.type.startsWith('image/') || /\.(png|jpe?g|gif|webp)$/i.test(file.name) ? 'original photo' : 'page images + readable text'}
                </span>
              </div>
              <dl className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2">
                <div><dt className="inline text-indigo-700">Connection: </dt><dd className="inline">{extractionTarget.connection_name || 'Configured connection'}</dd></div>
                <div><dt className="inline text-indigo-700">Real host: </dt><dd className="inline font-mono">{extractionTarget.host}</dd></div>
                <div><dt className="inline text-indigo-700">Model: </dt><dd className="inline">{extractionTarget.model || 'Model default'}</dd></div>
                <div><dt className="inline text-indigo-700">Reasoning effort: </dt><dd className="inline">{extractionTarget.effort === 'none' ? 'None' : extractionTarget.effort ?? 'Model default'}</dd></div>
              </dl>
              <p className="text-indigo-900">{documentScopeSentence(file, extractionTarget)}</p>
              <p className="text-xs text-indigo-800">Selecting a file or opening Settings sends nothing. Sending starts one extraction; switching providers or resending is never automatic.</p>
            </section>
          ) : (
            <div role="status" className="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-950">
              <p className="font-medium">AI statement extraction is not configured</p>
              <p className="mt-0.5">
                {aiSettings?.can_manage
                  ? 'Add a connection and choose it for Statement extraction in Settings. CSV import still works.'
                  : 'Ask an instance administrator to configure Statement extraction. CSV import still works and you never need to provide a key.'}
              </p>
              {aiSettings?.can_manage && <Link to="/settings" onClick={requestClose} className="mt-1 inline-block font-medium underline">Open AI settings</Link>}
            </div>
          )
        )}

        {showJobStatus && (
          <div role="status" aria-live="polite" className={`rounded-md border px-3 py-3 text-sm ${startPhase === 'failed' ? 'border-red-200 bg-red-50 text-red-800' : 'border-indigo-200 bg-indigo-50 text-indigo-950'}`}>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <p className="font-medium">{phaseLabel}…</p>
              {jobID != null && <span className="text-xs">Job #{jobID}</span>}
            </div>
            {startPhase !== 'failed' && (
              <>
                <p className="mt-1">Reading “{job?.file_name || file?.name || 'statement'}”. Uploading, Extracting and Checking are the actual phases; there is no estimated percentage.</p>
                {jobID != null && <p className="mt-1 text-xs text-indigo-800">You can close this dialog. The extraction keeps running and appears in this account’s import history as Resume preview. Closing does not cancel sent content or post anything to the ledger.</p>}
              </>
            )}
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
            <p className="font-medium">You already imported this exact statement. Nothing was sent.</p>
            <p className="mt-0.5">
              {duplicateInfo?.file_name ? `Previous file: “${duplicateInfo.file_name}”` : 'A matching import is in this account’s history.'}
              {duplicateInfo?.imported_at ? ` · imported ${new Date(duplicateInfo.imported_at).toLocaleDateString()}` : ''}
            </p>
            <button
              type="button"
              onClick={() => historyRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' })}
              className="mt-2 rounded-md bg-indigo-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-indigo-700"
            >
              View previous import
            </button>
            <details className="mt-2 text-xs">
              <summary className="cursor-pointer font-medium">Extract again</summary>
              <p className="mt-1">
                Extracting again is a new paid request to the AI service. It only overrides the whole-file duplicate check; per-transaction duplicates are still skipped. Nothing has been sent yet.
              </p>
              <button
                type="button"
                onClick={() => void runExtract(true)}
                disabled={working}
                className="mt-1.5 rounded-md border border-amber-400 bg-white px-2.5 py-1 text-xs font-medium text-amber-900 hover:bg-amber-100 disabled:opacity-50"
              >
                Extract again
              </button>
            </details>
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
              setRowCategories({})
              void runCSV(false, { ...preview.mapping, flip_sign: flip }).then((ok) => {
                if (!ok) setFlipSign(!flip)
              })
            }}
          />
        )}

        {preview && mode === 'ai' && <StatementPreviewHeader result={preview} account={account} />}

        {preview && mode === 'ai' && job?.content_hash && (
          <section aria-label="Original document" className="rounded-md border border-gray-200 bg-white px-3 py-2 text-xs text-gray-700">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-medium text-gray-800">Original document for checking:</span>
              {originalURL ? (
                <a
                  href={originalURL + (preview.source === 'pdf' ? '#page=1' : '')}
                  target="_blank"
                  rel="noreferrer"
                  className="rounded border border-indigo-300 bg-indigo-50 px-2 py-0.5 font-medium text-indigo-700"
                >
                  Open original {preview.source === 'pdf' ? 'page 1' : 'photo'}
                </a>
              ) : (
                <label className="cursor-pointer rounded border border-gray-300 bg-gray-50 px-2 py-0.5 font-medium text-gray-700">
                  Choose local original to view (not sent)
                  <input
                    type="file"
                    className="sr-only"
                    accept="application/pdf,image/png,image/jpeg,image/gif,image/webp"
                    onChange={(e) => void chooseLocalOriginal(e.target.files?.[0] ?? null)}
                  />
                </label>
              )}
              <span className="text-gray-500">Checked against content fingerprint {job.content_hash.slice(0, 12)}…</span>
            </div>
            {evidenceError && <p role="alert" className="mt-1 text-red-700">{evidenceError}</p>}
            {!originalURL && <p className="mt-1 text-gray-500">The browser only needs the original here for local viewing. Choosing it never uploads or calls the model again.</p>}
          </section>
        )}

        {preview && mode === 'ai' && (blockingIssues.length > 0 || (preview.statement?.issues?.length ?? 0) > 0) && (
          <section aria-label="Statement checks" className="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-950">
            {blockingIssues.length > 0 && (
              <p className="font-medium">Import is blocked. Only these diagnostics are available; fix the file and start a new preview, or discard this preview.</p>
            )}
            <ul className="mt-1 list-disc space-y-0.5 pl-5 text-xs">
              {(preview.statement?.issues ?? []).map((issue, index) => (
                <li key={`${issue.code}-${issue.page ?? 0}-${index}`} className={issue.severity === 'blocking' ? 'text-red-800' : 'text-amber-900'}>
                  {issue.page ? `Page ${issue.page}: ` : ''}{issue.message}
                </li>
              ))}
              {preview.reconciled === false && !(preview.statement?.issues ?? []).some((i) => i.code === 'unbalanced') && (
                <li className="text-red-800">The row total does not match the statement total.</li>
              )}
              {preview.error_count > 0 && (
                <li className="text-red-800">{preview.error_count} row{preview.error_count === 1 ? '' : 's'} could not be read and cannot be skipped into a partial import.</li>
              )}
            </ul>
          </section>
        )}

        {preview && <ImportDecisions result={preview} review={review} account={account} busy={working} revise={revise} />}
        {preview && <PreviewSummary result={preview} currency={account?.currency} originalURL={mode === 'ai' ? originalURL : null}
          categories={categories} rowCategories={rowCategories} disabled={working} onCardCategoryChange={chooseRowCategory} />}
        {preview && mode === 'ai' && !preview.closing_balance &&
          ((account && isBrokerage(account)) || (preview.positions?.length ?? 0) > 0) && (
            <p className="text-sm text-gray-700">
              No separate cash balance was verified. The account total will not change your cash balance.
            </p>
          )}

        {accountID && (
          <div ref={(el) => { historyRef.current = el }}>
            <ImportHistoryList
              accountID={Number(accountID)}
              entries={historyReady?.entries ?? null}
              active={historyReady?.active ?? null}
              failed={historyReady?.failed ?? false}
              currency={account?.currency}
              onUndone={handleUndone}
              onRefused={handleUndoRefused}
              onResume={resumeJob}
              busy={working}
            />
          </div>
        )}

        {preview && blockingIssues.length === 0 && needsAck && (
          <label className="flex items-start gap-2 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900">
            <input
              type="checkbox"
              className="mt-0.5"
              checked={reviewedAck}
              onChange={(e) => setReviewedAck(e.target.checked)}
            />
            <span>
              {(preview.review_count ?? 0) > 0
                ? `${preview.review_count} row${preview.review_count === 1 ? ' was' : 's were'} read with low confidence.`
                : 'Some statement checks could not be independently verified.'}{' '}
              I’ve reviewed the flagged rows and warnings above and want to import them.
            </span>
          </label>
        )}
      </div>

      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-gray-200 px-5 py-3">
        <span className="text-xs text-gray-500">
          {showJobStatus && startPhase !== 'failed' ? `${phaseLabel}…` : preview && pendingCategoryRows ? 'Choose a category for the highlighted card refund before importing.' : preview ? `${preview.total_rows} row${preview.total_rows === 1 ? '' : 's'} read` : ''}
        </span>
        <div className="flex flex-wrap gap-2">
          <button type="button" onClick={requestClose} disabled={closingUpload} className="rounded-md border border-gray-300 px-3 py-1.5 text-sm disabled:opacity-40">
            {preview || (jobID != null && activeJobProcessing) ? 'Close' : 'Cancel'}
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
                disabled={busy !== false || !canSave || reviewBlocksCommit || pendingCategoryRows}
                className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
              >
                <UploadCloud size={15} />
                {busy === 'commit' ? 'Importing…' : label ?? (preview ? `Import ${preview.new_count} new` : 'Import')}
              </button>
            </>
          ) : !preview ? (
            <button
              type="button"
              onClick={() => void runExtract()}
              disabled={working || !file || !accountID || !extractionTarget || aiSettingsLoading}
              className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
            >
              <Sparkles size={15} />
              {startPhase === 'uploading' ? 'Uploading…' : startPhase === 'extracting' ? 'Extracting…' : startPhase === 'checking' ? 'Checking…' : 'Send & preview'}
            </button>
          ) : (
            <>
              <button
                type="button"
                onClick={() => void discardPreview()}
                disabled={working || jobID == null}
                className="rounded-md border border-gray-300 bg-white px-3 py-1.5 text-sm text-red-700 hover:bg-red-50 disabled:opacity-50"
              >
                {busy === 'discard' ? 'Discarding…' : 'Discard preview'}
              </button>
              {blockingIssues.length === 0 && (
                <button
                  type="button"
                  onClick={runCommitJob}
                  disabled={working || jobID == null || !canSave || reviewBlocksCommit || pendingCategoryRows}
                  className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
                >
                  <UploadCloud size={15} />
                  {busy === 'commit' ? 'Importing…' : label ?? (hasObservations ? 'Save statement' : `Import ${preview.new_count} new`)}
                </button>
              )}
            </>
          )}
        </div>
      </div>
    </ModalShell>
  )
}

// A row the server identified as a non-purchase credit (repayment, refund,
// cashback/reward/statement credit/tax refund, or a chosen real category) is
// not evidence that purchases were exported backwards. Generic ambiguous
// positive rows stay in the warning count so reversed spending is still caught.
function isIdentifiedCredit(row: ImportResult['rows'][number]): boolean {
  const credit = row.card_credit
  if (!credit) return false
  if (credit.category_id != null) return true
  if (credit.treatment === 'transfer' || credit.treatment === 'refund') return true
  return ['repayment', 'refund', 'cashback', 'rewards', 'statement_credit', 'tax_refund'].includes(credit.nature)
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
  let potentialIn = 0
  let potentialOut = 0
  for (const row of result.rows) {
    // Duplicates, excluded/review rows, invalid rows and non-flow rows never
    // vote on the statement's direction.
    if (row.status !== 'new' || row.symbol || !row.amount.trim()) continue
    if (['opening', 'closing', 'position'].includes(row.activity ?? '')) continue
    const negative = row.amount.trim().startsWith('-')
    const identified = isIdentifiedCredit(row)
    if (negative) {
      moneyOut = addDecimal(moneyOut, absDecimal(row.amount))
      outCount++
      if (!identified) potentialOut++
    } else {
      moneyIn = addDecimal(moneyIn, row.amount)
      inCount++
      if (!identified) potentialIn++
    }
  }
  const suspicious = liability && !result.mapping.flip_sign && potentialIn > potentialOut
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

function StatementPreviewHeader({ result, account }: { result: ImportResult; account?: Account }) {
  const s = result.statement
  if (!s) return null
  const cc = s.credit_card
  return (
    <section aria-label="Statement summary" className="rounded-md border border-gray-200 bg-gray-50 p-3 text-sm">
      <h3 className="text-xs font-semibold uppercase tracking-wide text-gray-500">Statement preview</h3>
      <dl className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1.5 sm:grid-cols-4">
        <div><dt className="text-xs text-gray-500">Destination account</dt><dd className="font-medium text-gray-900">{account?.name ?? 'Selected account'}</dd></div>
        <div><dt className="text-xs text-gray-500">Institution</dt><dd className="font-medium text-gray-900">{s.institution || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-gray-500">Account suffix</dt><dd className="font-medium text-gray-900">{s.account_last4 || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-gray-500">Currency</dt><dd className="font-medium text-gray-900">{s.currency || account?.currency || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-gray-500">Statement period</dt><dd className="text-gray-800">{s.period_start || '?'} → {s.period_end || '?'}</dd></div>
        <div><dt className="text-xs text-gray-500">Pages processed</dt><dd className="text-gray-800">{s.processed_pages} / {s.page_count}</dd></div>
        <div><dt className="text-xs text-gray-500">Sent to</dt><dd className="break-all text-gray-800">{s.target_host || 'Configured host'}</dd></div>
        <div><dt className="text-xs text-gray-500">Model · effort</dt><dd className="break-all text-gray-800">{s.model || 'Model default'} · {s.effort ? (s.effort === 'none' ? 'None' : s.effort) : 'Model default'}</dd></div>
      </dl>
      {(s.summary?.opening || s.summary?.closing || s.summary?.debits || s.summary?.credits) && (
        <p className="mt-2 text-xs text-gray-700">
          Statement figures:
          {s.summary.opening && <> opening {s.summary.opening}</>}
          {s.summary.debits && <> · debits {s.summary.debits}</>}
          {s.summary.credits && <> · credits {s.summary.credits}</>}
          {s.summary.net && <> · net {s.summary.net}</>}
          {s.summary.closing && <> · closing {s.summary.closing}</>}
        </p>
      )}
      {cc && (cc.statement_balance || cc.minimum_payment || cc.due_date) && (
        <p className="mt-1 text-xs text-gray-700">
          Credit card details from the statement (not saved to the account):
          {cc.statement_balance && <> balance due {cc.statement_balance}</>}
          {cc.minimum_payment && <> · minimum {cc.minimum_payment}</>}
          {cc.due_date && <> · due {cc.due_date}</>}
        </p>
      )}
      {s.image_only_pages && s.image_only_pages.length > 0 && (
        <p className="mt-1 text-xs text-amber-800">Image-only pages (not independently text-verified): {s.image_only_pages.join(', ')}</p>
      )}
    </section>
  )
}

function PreviewSummary({
  result,
  currency,
  originalURL,
  categories,
  rowCategories,
  disabled,
  onCardCategoryChange,
}: {
  result: ImportResult
  currency?: string
  originalURL?: string | null
  categories: PickerCategory[]
  rowCategories: ImportRowCategories
  disabled: boolean
  onCardCategoryChange: (rowKey: string, value: string) => void
}) {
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
              <th className="hidden whitespace-nowrap px-3 py-1.5 font-medium sm:table-cell">Date</th>
              <th className="px-2 py-1.5 font-medium sm:px-3">Description and source</th>
              <th className="px-2 py-1.5 text-right font-medium sm:px-3">Amount</th>
              <th className="hidden whitespace-nowrap px-2 py-1.5 font-medium sm:table-cell sm:px-3">Page</th>
              <th className="hidden whitespace-nowrap px-2 py-1.5 font-medium sm:table-cell sm:px-3">Status / reason</th>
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
                    {/* Phones drop the Date and Status columns so description and treatment stay readable (#554). */}
                    <div className="text-xs text-gray-500 sm:hidden">{dateCell}</div>
                    <div className="mb-1 flex flex-wrap items-center gap-1.5 sm:hidden">
                      <StatusTag status={row.status} />
                      {row.needs_review && row.status !== 'error' && (
                        <span title={`low confidence: ${(row.confidence * 100).toFixed(0)}%`} className="text-amber-600">
                          <AlertTriangle size={13} />
                        </span>
                      )}
                    </div>
                    <div>{row.status === 'error' ? <span className="text-red-600">{row.error}</span> : row.description || <span className="text-gray-400">—</span>}</div>
                    {row.posted_date && <div className="mt-0.5 text-xs text-gray-500">Posted <DateDisplay value={row.posted_date} /></div>}
                    {row.memo_lines && row.memo_lines.length > 0 && (
                      <div className="mt-0.5 text-xs text-gray-600">{row.memo_lines.join(' · ')}</div>
                    )}
                    {(row.source_text || row.source_locator) && (
                      <div className="mt-1 border-l-2 border-gray-200 pl-2 text-xs text-gray-500">
                        {row.source_text && <span>“{row.source_text}”</span>}
                        {row.source_locator && <span className="ml-1 font-mono">[{row.source_locator}]</span>}
                      </div>
                    )}
                    {row.status === 'new' && row.card_credit && (
                      <div className="mt-1.5 space-y-1 rounded-md border border-indigo-100 bg-indigo-50/60 px-2 py-1.5 text-xs text-indigo-950">
                        <p>{row.card_credit.detail}</p>
                        <CategoryPicker
                          label={`Category for ${row.description || 'card credit'} (line ${row.line})`}
                          value={String(rowCategories[row.card_credit.row_key] ?? row.card_credit.category_id ?? '')}
                          placeholder={row.card_credit.needs_category ? 'Choose a category…' : (row.card_credit.category_name ?? 'Uncategorized (counted as income)')}
                          categories={categories}
                          disabled={disabled}
                          onChange={(value) => onCardCategoryChange(row.card_credit!.row_key, value)}
                        />
                      </div>
                    )}
                  </td>
                  <td className="whitespace-nowrap px-2 py-1.5 text-right sm:px-3">
                    {row.status === 'error' ? '' : row.symbol ? <>{row.amount} {row.symbol}{row.cash && <><br />{row.cash} {currency}</>}</> : <AmountDisplay amount={row.amount} currency={currency} signed />}
                  </td>
                  <td className="hidden whitespace-nowrap px-2 py-1.5 text-gray-600 sm:table-cell sm:px-3">
                    {row.page ? (
                      originalURL && result.source === 'pdf'
                        ? <a href={`${originalURL}#page=${row.page}`} target="_blank" rel="noreferrer" className="font-medium text-indigo-700 underline">p. {row.page}</a>
                        : <span>p. {row.page}</span>
                    ) : '—'}
                  </td>
                  <td className="hidden px-2 py-1.5 sm:table-cell sm:px-3">
                    <div className="flex items-center gap-1.5 whitespace-nowrap">
                      <StatusTag status={row.status} />
                      {row.needs_review && row.status !== 'error' && (
                        <span title={`low confidence: ${(row.confidence * 100).toFixed(0)}%`} className="text-amber-600">
                          <AlertTriangle size={13} />
                        </span>
                      )}
                    </div>
                    {row.needs_review && row.status !== 'error' && (
                      <p className="mt-0.5 text-xs text-amber-700">Check against page {row.page ?? 'source'}: lower confidence ({(row.confidence * 100).toFixed(0)}%).</p>
                    )}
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
  active,
  failed,
  currency,
  onUndone,
  onRefused,
  onResume,
  busy,
}: {
  accountID: number
  entries: ImportHistoryEntry[] | null
  active: ImportJob[] | null
  failed: boolean
  currency?: string
  onUndone: (entry: ImportHistoryEntry) => void
  onRefused: () => void
  onResume: (job: ImportJob) => void
  busy: boolean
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
  if (entries === null && active === null) {
    return <p className="text-xs text-gray-500">Loading import history…</p>
  }
  if (failed) {
    return <p className="text-xs text-red-600">Couldn’t load import history.</p>
  }
  const activeJobs = active ?? []
  const history = entries ?? []
  return (
    <section aria-label="Import history" id="import-history">
      {activeJobs.length > 0 && (
        <div className="mb-3">
          <h3 className="mb-1 text-xs font-medium uppercase text-gray-500">In progress and awaiting preview</h3>
          <ul className="divide-y divide-gray-100 rounded-md border border-indigo-200 bg-indigo-50/50 text-sm">
            {activeJobs.map((job) => (
              <li key={job.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                <div>
                  <p className="font-medium text-gray-800 break-all">{job.file_name || `${job.source.toUpperCase()} extraction`}</p>
                  <p className="text-xs text-gray-600">
                    {job.status === 'processing'
                      ? job.phase === 'checking' ? 'Checking the extracted rows…' : 'Extracting…'
                      : 'Preview ready to review'}
                    {' · '}nothing has been posted to the ledger
                  </p>
                </div>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => onResume(job)}
                  className="rounded border border-indigo-300 bg-white px-2 py-1 text-xs font-medium text-indigo-700 disabled:opacity-50"
                >
                  Resume preview
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
      <h3 className="mb-1 text-xs font-medium uppercase text-gray-500">Previous imports</h3>
      {history.length === 0 ? (
        <p className="text-xs text-gray-500">No completed imports into this account yet.</p>
      ) : (
      <ul className="divide-y divide-gray-100 rounded-md border border-gray-200 text-sm">
        {history.map((e) => (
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
              <BlockedUndoNote blocker={history.find((b) => b.job_id === e.undo_blocked_by)} />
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
      )}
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

function Field({ label, children, after }: { label: string; children: ReactNode; after?: ReactNode }) {
  return (
    <div className="block">
      <label className="block">
        <span className="mb-1 block text-xs font-medium text-gray-600">{label}</span>
        {children}
      </label>
      {after}
    </div>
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
