import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Sparkles, UploadCloud } from 'lucide-react'
import { requestImportActivity } from '../api/importActivity'
import { ImportError, commitImportJob, discardImportJob, getImportJob, readImport, uploadImport } from '../api/imports'
import { getGlobalAISettings } from '../api/aiSettings'
import { useCategoriesStore } from '../store/categoriesStore'
import { isBrokerage } from '../lib/accountActions'
import { isLiabilityType, type Account } from '../types/account'
import type { GlobalAISettings, GlobalAIUseCase } from '../types/aiSettings'
import type { ColumnMapping, ImportActivity, ImportHistoryEntry, ImportJob, ImportResult, ImportReview, ImportRowCategories, PriorImport, SampleRow } from '../types/transaction'
import { Fold, ImportDecisions, ImportDetails } from './ImportDecisions'
import { LoadFailed } from './LoadFailed'
import { ModalShell } from './ModalShell'
import { AssetTypeChooser } from './import/AssetTypeChooser'
import { ColumnMapper, type AmountShape } from './import/ColumnMapper'
import { CsvColumnHelp } from './import/CsvColumnHelp'
import { BatchSendDestination } from './import/BatchSendDestination'
import { AlreadyImported } from './import/DuplicateNotices'
import { FileChooser } from './import/FileChooser'
import { ImportHistoryList } from './import/ImportHistoryList'
import { ImportManifest } from './import/ImportManifest'
import { ImportOutcome } from './import/ImportOutcome'
import { ImportProgress } from './import/ImportProgress'
import { NotOnStatement } from './import/NotOnStatement'
import { OriginalDocument } from './import/OriginalDocument'
import { PreviewResult } from './import/PreviewResult'
import { HIDDEN_WHEN_PROVEN } from './import/statementIssues'
import { PreviewSummary } from './import/PreviewSummary'
import { SendDestination } from './import/SendDestination'
import { AmountColumns, FlipSigns, SignCheck } from './import/SignCheck'
import { StatementAssets } from './import/StatementAssets'
import { StatementChecks } from './import/StatementChecks'
import { StatementPreviewHeader } from './import/StatementPreviewHeader'
import { SymbolChanges } from './import/SymbolChanges'
import { PHASE_LABEL, errMsg, fileMode, hashFileHex, importErrMsg, isUnopened, isUnread, jobFailureMessage, jobPhase, openColumnsMessage, sendErrMsg } from './import/importFile'
import { manifestState, sortManifestRows, type ManifestRow } from './import/manifest'
import { openDecisions } from './import/decisions'
import { signTotals } from './import/signTotals'
import { Field } from './Field'
import { inputClass } from './fieldStyles'
import { keptOriginal, useOriginalDocument } from './import/useOriginalDocument'
import { useReadingJobs } from './import/useReadingJobs'

type Props = {
  accounts: Account[]
  // Preselect this account when opened from a per-account affordance.
  initialAccountID?: number
  // Open on this reading: its progress, its preview or why it failed.
  initialJob?: ImportJob
  // Open on the list of statements to review, also when only failed ones are left.
  showList?: boolean
  onClose: () => void
  // Called after a successful commit so the caller can refresh its list.
  onImported: (result: ImportResult) => void
  // Called after an import is undone so the caller can refresh its list.
  onUndone?: () => void
  // Called after a failure is dismissed so the caller can refresh its reminder.
  onDismissed?: () => void
}

type History = ImportActivity & { accountID: string; loadFailed: boolean }

// Reading is how the owner had a file read: with AI or, for a CSV, without.
type Reading = { consent: boolean; allowDuplicate?: boolean }

// ImportTransactionsModal drives statement import. Every file takes one way: it is
// uploaded and read in the background as a job, whose preview can be resumed,
// imported, discarded or undone. AI reads a PDF or photo and helps with a CSV,
// only after an explicit click. Notices about a preview inform the owner and never
// disable Import.
export function ImportTransactionsModal({ accounts, initialAccountID, initialJob, showList = false, onClose, onImported, onUndone, onDismissed }: Props) {
  const importable = useMemo(() => accounts.filter((a) => a.account_type !== 'fixed_asset'), [accounts])
  const [accountID, setAccountID] = useState(
    initialAccountID && importable.some((a) => a.id === initialAccountID) ? String(initialAccountID) : '',
  )
  const [files, setFiles] = useState<File[]>(() => {
    const keptFile = keptOriginal(initialJob)
    return keptFile ? [keptFile] : []
  })
  const file = files.length === 1 ? files[0] : null
  const [preview, setPreview] = useState<ImportResult | null>(initialJob?.preview ?? null)
  const [outcome, setOutcome] = useState<ImportResult | null>(null)
  const [review, setReview] = useState<ImportReview>({})
  const [rowCategories, setRowCategories] = useState<ImportRowCategories>({})
  // The shared catalog keeps icons, colors and hierarchy; re-read it on open.
  const categories = useCategoriesStore((s) => s.categories)
  const fetchCategories = useCategoriesStore((s) => s.fetch)
  const categoriesFailed = useCategoriesStore((s) => s.error != null)
  const [job, setJob] = useState<ImportJob | null>(initialJob ?? null)
  const [busy, setBusy] = useState<false | 'preview' | 'extract' | 'commit' | 'discard'>(false)
  const [uploaded, setUploaded] = useState(false)
  // The owner allowed a second import of the chosen file.
  const [again, setAgain] = useState(false)
  const [error, setError] = useState<string | null>(() => jobMessage(initialJob))
  const [notice, setNotice] = useState<string | null>(null)
  const [duplicate, setDuplicate] = useState<{ prior: PriorImport | null; reading: Reading } | null>(null)
  const [historyVersion, setHistoryVersion] = useState(0)
  const [historyState, setHistoryState] = useState<History | null>(null)
  const [listUpdating, setListUpdating] = useState(false)
  const [dismissing, setDismissing] = useState<number | null>(null)
  const [dismissFailed, setDismissFailed] = useState<number | null>(null)
  const [aiSettings, setAiSettings] = useState<GlobalAISettings | null>(null)
  const [aiSettingsLoading, setAiSettingsLoading] = useState(true)
  const [aiSettingsError, setAiSettingsError] = useState<string | null>(null)
  const historyRef = useRef<HTMLDivElement | null>(null)
  const errorRef = useRef<HTMLDivElement | null>(null)
  const [listOpen, setListOpen] = useState(false)
  const [manifest, setManifest] = useState<ManifestRow[] | null>(null)
  const seenHistoryVersion = useRef(historyVersion)
  const [fromList, setFromList] = useState(false)
  const [uploadingBatch, setUploadingBatch] = useState(false)
  const [savingBatch, setSavingBatch] = useState(false)
  const [batchProgress, setBatchProgress] = useState<{ done: number; total: number } | null>(null)
  const [batchDraft, setBatchDraft] = useState(false)
  const filesRef = useRef<File[]>([])
  filesRef.current = files
  const loadedAccount = useRef<string | null>(null)
  const skipAutoList = useRef(!!initialJob)
  const saveAbort = useRef<{ stop: boolean } | null>(null)
  // The column chooser of a CSV is open while headers are set.
  const [headers, setHeaders] = useState<string[] | null>(initialJob?.columns?.headers ?? null)
  const [samples, setSamples] = useState<SampleRow[]>(initialJob?.columns?.samples ?? [])
  const [mapping, setMapping] = useState<Partial<ColumnMapping>>(() => mappingFields(initialJob?.columns?.mapping))
  const [amountShape, setAmountShape] = useState<AmountShape>(() => shapeOf(initialJob?.columns?.mapping))
  // The turned signs show at once while the preview that has them loads.
  const [flipping, setFlipping] = useState<boolean | null>(null)
  // What the owner chose before the file was read once more.
  const kept = useRef<ImportReview>({})
  // runSeq invalidates a preview response when the file, account or dialog
  // changed while it was in flight, so it cannot land on a new selection.
  const runSeq = useRef(0)
  useEffect(() => () => { runSeq.current++; if (saveAbort.current) saveAbort.current.stop = true }, [])

  const account = useMemo(() => importable.find((a) => String(a.id) === accountID), [importable, accountID])
  const multiple = files.length > 1 || (batchDraft && files.length > 0)
  const batchNeedsAI = multiple && files.some((f) => fileMode(f) === 'ai')
  const mode: 'csv' | 'ai' = job ? (job.source === 'csv' ? 'csv' : 'ai')
    : file ? fileMode(file)
      : multiple ? (files.some((f) => fileMode(f) === 'ai') ? 'ai' : 'csv') : 'csv'
  const original = useOriginalDocument(file, preview && mode === 'ai' ? job?.content_hash : undefined)
  const extractionTarget = aiSettings?.use_cases.find((u) => u.key === 'statement_extraction' && u.enabled)
  const history = historyState?.accountID === accountID ? historyState : null
  const failed = job?.status === 'failed'
  // The buttons stay in view while the top of a long form does not.
  useEffect(() => { if (error) errorRef.current?.scrollIntoView?.({ block: 'center' }) }, [error, job])
  const refreshHistory = () => setHistoryVersion((v) => v + 1)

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

  useEffect(() => { void fetchCategories() }, [fetchCategories])

  useEffect(() => {
    if (!accountID) return
    let cancelled = false
    const fresh = seenHistoryVersion.current !== historyVersion
    seenHistoryVersion.current = historyVersion
    Promise.resolve().then(() => { if (!cancelled) setListUpdating(true) })
    requestImportActivity(Number(accountID), { fresh })
      .then((activity) => {
        if (cancelled) return
        setListUpdating(false)
        setHistoryState({ accountID, ...activity, loadFailed: false })
        const rows = serverManifestRows(activity)
        if (loadedAccount.current !== accountID) {
          loadedAccount.current = accountID
          // Only a waiting reading or preview opens the list by itself. When
          // the account has only failed attempts, Import still goes straight
          // to choosing files, unless the list itself was asked for.
          if (!skipAutoList.current && filesRef.current.length === 0 && (showList || activity.active.length > 0) && rows.length > 0) {
            setManifest(rows)
            setListOpen(true)
          }
        } else {
          setManifest((prev) => prev === null ? prev : mergeManifestRows(rows, prev))
        }
      })
      .catch(() => {
        if (cancelled) return
        setListUpdating(false)
        setHistoryState({ accountID, entries: [], active: [], failed: [], loadFailed: true })
      })
    return () => { cancelled = true }
  }, [accountID, historyVersion, showList])

  const handleUndone = (entry: ImportHistoryEntry) => {
    setHistoryState((h) => h && {
      ...h,
      entries: h.entries.map((e) => (e.job_id === entry.job_id ? entry : e)),
    })
    refreshHistory()
    onUndone?.()
  }

  // dismissFailure answers a failed attempt: on success its row leaves the
  // window at once, and the caller refreshes the account reminder; on failure
  // the row stays with its reason and says so.
  const dismissFailure = async (jobID: number) => {
    if (dismissing != null) return
    setDismissing(jobID)
    setDismissFailed(null)
    try {
      await discardImportJob(jobID)
      setHistoryState((h) => h && { ...h, failed: h.failed.filter((j) => j.id !== jobID) })
      setManifest((prev) => prev?.filter((r) => r.job?.id !== jobID) ?? prev)
      onDismissed?.()
      refreshHistory()
    } catch {
      setDismissFailed(jobID)
    } finally {
      setDismissing(null)
    }
  }

  // A changed column choice takes the preview away: it was read from others.
  const changeColumns = (apply: () => void) => {
    apply()
    setPreview(null)
  }

  // show replaces the preview; choices made on an earlier one never carry over.
  const show = (nextJob: ImportJob | null, nextPreview: ImportResult | null) => {
    setJob(nextJob)
    setPreview(nextPreview)
    setReview({})
    setRowCategories({})
    setFlipping(null)
  }
  // chooseColumns opens the column chooser, or closes it.
  const chooseColumns = useCallback((from: { headers: string[]; samples?: SampleRow[]; mapping?: Partial<ColumnMapping> } | null) => {
    setHeaders(from?.headers ?? null)
    setSamples(from?.samples ?? [])
    setMapping(mappingFields(from?.mapping))
    setAmountShape(shapeOf(from?.mapping))
  }, [])
  const clearMessages = () => {
    setError(null)
    setNotice(null)
    setDuplicate(null)
  }
  const startOver = (next: File[] | File | null) => {
    runSeq.current++
    const list = next == null ? [] : Array.isArray(next) ? next : [next]
    setFiles(list)
    setBatchDraft(list.length > 1)
    setAgain(false)
    show(null, null)
    clearMessages()
    kept.current = {}
    chooseColumns(null)
  }

  // finish closes after a complete import and stays to list anything left out.
  const finish = (result: ImportResult) => {
    onImported(result)
    if (fromList) {
      const importedKey = job ? `job-${job.id}` : `imported-${Date.now()}`
      const importedName = job?.file_name || file?.name || 'Statement'
      setManifest((prev) => {
        const rows = prev ?? []
        const idx = job ? rows.findIndex((r) => r.job?.id === job.id) : -1
        if (idx >= 0) {
          const next = [...rows]
          next[idx] = { ...next[idx], local: 'imported', localReason: undefined }
          return next
        }
        return [...rows, { key: importedKey, fileName: importedName, job: job ?? undefined, local: 'imported' }]
      })
      setFromList(false)
      startOver(null)
      setListOpen(true)
      if (result.rows?.some(isUnread) || result.positions?.some(isUnread)) {
        setNotice('Saved, with some rows left out. Open the import history for details.')
      }
      refreshHistory()
      return
    }
    if (result.rows?.some(isUnread) || result.positions?.some(isUnread)) {
      startOver(null)
      setOutcome(result)
      refreshHistory()
    } else {
      onClose()
    }
  }

  // revise previews the import again with other choices. AI is not asked.
  const revise = useCallback(async (jobID: number, next: ImportReview, choices: ImportRowCategories): Promise<boolean> => {
    const seq = ++runSeq.current
    setBusy('preview')
    setError(null)
    try {
      const result = await commitImportJob(jobID, { ...next, preview: true }, choices)
      if (seq !== runSeq.current) return true
      setPreview(result)
      setReview(next)
      setRowCategories(choices)
      return true
    } catch (err) {
      if (seq !== runSeq.current) return true
      setError(errMsg(err))
      return false
    } finally {
      if (seq === runSeq.current) setBusy(false)
    }
  }, [])
  const change = async (next: ImportReview, choices = rowCategories): Promise<boolean> =>
    !busy && !!preview && !!job && revise(job.id, next, choices)

  const receiveJob = useCallback((next: ImportJob) => {
    setJob(next)
    if (next.status === 'processing') return
    if (next.preview) {
      setPreview(next.preview)
      chooseColumns(null)
      if (Object.keys(kept.current).length) void revise(next.id, kept.current, {})
    } else if (next.columns) {
      const { mapping: known, headers: names, samples: rows } = next.columns
      setHeaders(names)
      setSamples(rows ?? [])
      // Without a suggestion, what the owner chose before stays.
      if (known) {
        setMapping(mappingFields(known))
        setAmountShape(shapeOf(known))
      }
    }
    if (next.status === 'failed' && next.error_code === 'target_changed') void loadAISettings()
    setError(jobMessage(next))
    setHistoryVersion((v) => v + 1)
  }, [chooseColumns, loadAISettings, revise])

  // read has the chosen file read, or a waiting CSV once more. Only the click on
  // a button that says so consents to AI, for the destination on screen; a changed
  // one is shown again first.
  const read = async ({ consent, allowDuplicate = again }: Reading, askColumns = false) => {
    const withAI = consent && !!extractionTarget
    const waiting = job?.status === 'extracted' && mode === 'csv' ? job : null
    if (!waiting && !file) return
    const columns = headers && !askColumns
      ? { ...mapping, ...(amountShape === 'single' ? { debit: undefined, credit: undefined } : { amount: undefined }) }
      : undefined
    if (columns && !(columns.date && columns.description && (columns.amount || columns.debit || columns.credit))) {
      setError('Map the date, amount and description columns first.')
      return
    }
    const seq = ++runSeq.current
    setAgain(allowDuplicate)
    clearMessages()
    setUploaded(false)
    setBusy(waiting ? 'preview' : 'extract')
    const options = { consent: withAI, configVersion: withAI ? aiSettings?.version : undefined }
    try {
      const next = waiting
        ? await readImport(waiting.id, { ...options, columns })
        : await uploadImport(Number(accountID), file!, { ...options, allowDuplicate, onUploaded: () => setUploaded(true) })
      if (seq !== runSeq.current) return
      // Other columns change what a line says, but not what a symbol is. They
      // already say which way the money goes, as the preview showed it.
      kept.current = waiting ? ownChoices(columns ? { ...review, activities: undefined, flip_signs: undefined } : review) : {}
      show(null, null)
      receiveJob(next)
    } catch (err) {
      if (seq !== runSeq.current) return
      const code = err instanceof ImportError ? err.code : undefined
      if (err instanceof ImportError && code === 'DUPLICATE_STATEMENT') {
        setDuplicate({ prior: (err.data as { prior?: PriorImport } | undefined)?.prior ?? null, reading: { consent } })
        return
      }
      if (code === 'AI_TARGET_CHANGED' || code === 'AI_IMPORT_UNAVAILABLE') await loadAISettings()
      setError(code === 'AI_TARGET_CHANGED'
        ? 'AI settings changed before sending. Nothing was sent; review the updated destination and click again.'
        : file ? await sendErrMsg(err, file) : importErrMsg(err))
    } finally {
      if (seq === runSeq.current) setBusy(false)
    }
  }

  // Ask for the job while it is being read, or once for a preview that a list
  // left out, and only while this dialog is open. That never sends the document
  // again.
  const pending = !!job && (job.status === 'processing' || isUnopened(job))
  const pollingID = pending ? job.id : null
  useEffect(() => {
    if (pollingID == null) return
    let live = true
    let timer: number | undefined
    const tick = async () => {
      let wait = 1000
      try {
        const next = await getImportJob(pollingID)
        if (!live) return
        receiveJob(next)
        if (next.status !== 'processing') return
      } catch {
        if (!live) return
        wait = 2000
      }
      timer = window.setTimeout(() => void tick(), wait)
    }
    timer = window.setTimeout(() => void tick(), 250)
    return () => {
      live = false
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [pollingID, receiveJob])

  // The list asks the shared reading poll for each of its own rows that is still
  // being read; the one open in the preview looks after itself.
  const listReadingIDs = manifest
    ? manifest
      .filter((row) => row.job?.status === 'processing' && !(fromList && job?.id === row.job.id))
      .map((row) => row.job!.id)
    : []
  useReadingJobs(listReadingIDs, (next) => {
    setManifest((prev) => {
      if (!prev) return prev
      const updated = new Map(next.map((item) => [item.id, item]))
      const rows: ManifestRow[] = []
      for (const row of prev) {
        const item = row.job ? updated.get(row.job.id) : undefined
        if (!item) rows.push(row)
        else if (item.discarded_at) continue
        else if (item.status === 'completed') rows.push({ ...row, job: item, local: 'imported', localReason: undefined })
        else rows.push({ ...row, job: item })
      }
      return rows
    })
  })

  const resumeJob = (active: ImportJob) => {
    if (listOpen) {
      setListOpen(false)
      setFromList(true)
    }
    startOver(keptOriginal(active))
    if (active.account_id) setAccountID(String(active.account_id))
    // A copy, so that the same failure opened twice comes into view twice.
    show({ ...active }, active.preview ?? null)
    if (active.columns) chooseColumns(active.columns)
    setError(jobMessage(active))
  }

  const chooseRowCategory = (rowKey: string, value: string) => {
    if (!value) return
    const previous = rowCategories
    const next = { ...rowCategories, [rowKey]: Number(value) }
    setRowCategories(next)
    void change(review, next).then((ok) => { if (!ok) setRowCategories(previous) })
  }

  const chooseAssetType = (symbol: string, kind: string) => {
    if (!kind) return
    void change({ ...review, asset_kinds: { ...review.asset_kinds, [symbol]: kind } })
  }

  const chooseActivity = (line: number, activity: string) => {
    if (!activity) return
    void change({ ...review, activities: { ...(review.activities ?? {}), [line]: activity } })
  }

  const runImport = async () => {
    if (!job) return
    setError(null)
    setBusy('commit')
    try {
      finish(await commitImportJob(job.id, {
        ...review,
        ...(preview?.version ? { version: preview.version } : {}),
      }, rowCategories))
    } catch (err) {
      const code = err instanceof ImportError ? err.code : undefined
      if (code === 'IMPORT_JOB_NOT_PENDING') {
        show(null, null)
        refreshHistory()
        setError('This file was already imported, from another tab or an earlier attempt. It’s listed in the import history below.')
        return
      }
      if (code === 'REVIEW_CHANGED' || code === 'DIFFERENCE_CHANGED') {
        const refreshed = await getImportJob(job.id).catch(() => null)
        if (refreshed) {
          show(refreshed, refreshed.preview ?? preview)
          setError('The ledger changed after this preview was read. We calculated it again without asking AI; review the differences and confirm again.')
          return
        }
      }
      setError(importErrMsg(err))
    } finally {
      setBusy(false)
    }
  }

  const discardPreview = async () => {
    if (!job) return
    setBusy('discard')
    setError(null)
    try {
      await discardImportJob(job.id)
      if (fromList) {
        setManifest((prev) => prev?.filter((r) => r.job?.id !== job.id) ?? prev)
        setFromList(false)
        startOver(null)
        setListOpen(true)
      } else {
        startOver(file)
      }
      setNotice('Preview discarded. Nothing was posted to your ledger.')
      refreshHistory()
    } catch (err) {
      setError(importErrMsg(err))
    } finally {
      setBusy(false)
    }
  }

  const updateManifestRow = (key: string, patch: (row: ManifestRow) => ManifestRow) => {
    setManifest((prev) => prev?.map((r) => (r.key === key ? patch(r) : r)) ?? prev)
  }

  const placeJob = (localKey: string, nextJob: ImportJob) => {
    setManifest((prev) => {
      if (!prev) return prev
      const existing = prev.find((r) => r.job?.id === nextJob.id && r.key !== localKey)
      if (existing) {
        return prev
          .filter((r) => r.key !== localKey)
          .map((r) => (r.key === existing.key ? { ...r, key: `job-${nextJob.id}`, job: nextJob } : r))
      }
      return prev.map((r) => (r.key === localKey ? { ...r, key: `job-${nextJob.id}`, job: nextJob } : r))
    })
  }

  const returnToList = () => {
    runSeq.current++
    setFromList(false)
    startOver(null)
    setError(null)
    setNotice(null)
    setListOpen(true)
    setHistoryVersion((v) => v + 1)
  }

  const openFromList = async (row: ManifestRow) => {
    if (!row.job || savingBatch || uploadingBatch) return
    setError(null)
    setNotice(null)
    let fetched = row.job
    if (fetched.status === 'extracted' && !fetched.preview) {
      setBusy('preview')
      try {
        fetched = await getImportJob(fetched.id)
      } catch (err) {
        setError(importErrMsg(err))
        return
      } finally {
        setBusy(false)
      }
    }
    setManifest((prev) => prev?.map((r) => (r.job?.id === fetched.id ? { ...r, job: fetched, localReason: undefined } : r)) ?? prev)
    setFromList(true)
    startOver(keptOriginal(fetched))
    if (fetched.account_id) setAccountID(String(fetched.account_id))
    show(fetched, fetched.preview ?? null)
    if (fetched.columns) chooseColumns(fetched.columns)
    setError(jobMessage(fetched))
    setListOpen(false)
  }

  // sendBatch sends every listed file once after the one explicit click. Each
  // file is still an ordinary import job; a duplicate is marked without asking AI.
  const sendBatch = async () => {
    if (!multiple || !accountID || uploadingBatch) return
    if (batchNeedsAI && !extractionTarget) return
    const batch = files
    const aiDestination = !!extractionTarget
    const configVersion = aiSettings?.version
    const nonce = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`
    const identities = await Promise.all(batch.map(async (f) => (await hashFileHex(f)) ?? `${f.name}:${f.size}:${f.lastModified}`))
    const seen = new Set<string>()
    const localRows: ManifestRow[] = batch.map((f, i) => {
      const row: ManifestRow = { key: `upload-${nonce}-${i}`, fileName: f.name }
      if (seen.has(identities[i])) return { ...row, local: 'already_imported', localReason: 'The same file is selected twice.' }
      seen.add(identities[i])
      return row
    })
    setManifest((prev) => (prev && prev.length ? [...prev, ...localRows] : localRows))
    setFiles([])
    setBatchDraft(false)
    setListOpen(true)
    setUploadingBatch(true)
    setBatchProgress({ done: 0, total: batch.length })
    setError(null)
    setNotice(null)
    let remaining: File[] = []
    for (let i = 0; i < batch.length; i++) {
      const row = localRows[i]
      const chosen = batch[i]
      if (row.local !== 'already_imported') {
        try {
          // CSV files are read on the Offbook server in a batch, never sent to
          // AI; only PDFs and photos carry the consent shown on screen.
          const fileConsent = aiDestination && fileMode(chosen) === 'ai'
          const uploaded = await uploadImport(Number(accountID), chosen, {
            consent: fileConsent,
            configVersion: fileConsent ? configVersion : undefined,
          })
          placeJob(row.key, uploaded)
        } catch (err) {
          const code = err instanceof ImportError ? err.code : undefined
          if (code === 'DUPLICATE_STATEMENT') {
            updateManifestRow(row.key, (r) => ({ ...r, local: 'already_imported', localReason: 'This file was already imported into this account.' }))
          } else if (code === 'AI_TARGET_CHANGED' || code === 'AI_IMPORT_UNAVAILABLE') {
            await loadAISettings()
            remaining = batch.slice(i)
            const later = new Set(localRows.slice(i).map((r) => r.key))
            setManifest((prev) => prev?.filter((r) => !(later.has(r.key) && !r.job)) ?? prev)
            break
          } else {
            const message = await sendErrMsg(err, chosen).catch(() => importErrMsg(err))
            updateManifestRow(row.key, (r) => ({ ...r, local: 'failed', localReason: message }))
          }
        }
      }
      setBatchProgress({ done: i + 1, total: batch.length })
    }
    setUploadingBatch(false)
    setBatchProgress(null)
    if (remaining.length > 0) {
      setFiles(remaining)
      setBatchDraft(true)
      setListOpen(false)
      setError('AI settings changed before sending. The remaining files were not sent; review the updated destination and click again.')
    }
  }

  // importReady saves every Ready statement, oldest first. Each preview is
  // recomputed just before its save; a statement that changed stays in the list.
  const importReady = async () => {
    if (!manifest || savingBatch) return
    const ready = sortManifestRows(manifest).filter((r) => manifestState(r) === 'ready' && r.job)
    if (ready.length === 0) return
    const existingLook = manifest.filter((r) => manifestState(r) === 'needs_look' || manifestState(r) === 'failed').length
    setSavingBatch(true)
    setError(null)
    setNotice(null)
    const control = { stop: false }
    saveAbort.current = control
    let saved = 0
    let lastResult: ImportResult | null = null
    for (const row of ready) {
      if (control.stop) break
      const id = row.job!.id
      for (let tries = 1; ; tries++) {
        try {
          const fresh = await getImportJob(id)
          setManifest((prev) => prev?.map((r) => (r.key === row.key ? { ...r, job: fresh, localReason: undefined } : r)) ?? prev)
          if (fresh.status !== 'extracted' || fresh.summary?.state !== 'ready' || !fresh.preview?.version) {
            if (fresh.status === 'extracted' && fresh.summary?.state === 'ready') {
              updateManifestRow(row.key, (r) => ({ ...r, localReason: 'Open this statement to review it again.' }))
            } else if (fresh.status !== 'extracted') {
              updateManifestRow(row.key, (r) => ({ ...r, localReason: fresh.status === 'failed' ? jobFailureMessage(fresh) : 'This statement is not ready to import.' }))
            }
            break
          }
          const result = await commitImportJob(id, { version: fresh.preview.version })
          saved++
          lastResult = result
          updateManifestRow(row.key, (r) => ({ ...r, local: 'imported', localReason: undefined }))
          break
        } catch (err) {
          const code = err instanceof ImportError ? err.code : undefined
          if (code === 'REVIEW_CHANGED' || code === 'DIFFERENCE_CHANGED') {
            // A bank sync can touch the ledger between the preview and the save.
            // Nothing was saved, so start again from a new preview.
            if (tries < 3 && !control.stop) continue
            const message = 'The ledger changed; open this statement to review it again.'
            try {
              const refreshed = await getImportJob(id)
              updateManifestRow(row.key, (r) => ({ ...r, job: refreshed, localReason: message }))
            } catch {
              updateManifestRow(row.key, (r) => ({ ...r, localReason: message }))
            }
          } else if (code === 'IMPORT_JOB_NOT_PENDING') {
            updateManifestRow(row.key, (r) => ({ ...r, localReason: 'This statement was already imported or changed. Open the list again to refresh.' }))
          } else {
            updateManifestRow(row.key, (r) => ({ ...r, localReason: `Couldn’t save this statement: ${importErrMsg(err)}` }))
          }
          break
        }
      }
    }
    saveAbort.current = null
    if (lastResult) onImported(lastResult)
    if (control.stop) return
    setSavingBatch(false)
    refreshHistory()
    const remainingLook = existingLook + (ready.length - saved)
    setNotice(remainingLook > 0
      ? `Imported ${saved} statement${saved === 1 ? '' : 's'}. ${remainingLook} still need${remainingLook === 1 ? 's' : ''} a look.`
      : `Imported ${saved} statement${saved === 1 ? '' : 's'}. Nothing left to look at.`)
  }

  // Offbook keeps the content of a CSV that waits, not of one that failed.
  const canRead = !!file || job?.status === 'extracted'
  const uploadingSingle = busy === 'extract'
  const uploading = uploadingSingle || uploadingBatch
  const phase = uploadingSingle ? (uploaded ? 'reading' : 'uploading') : pending ? jobPhase(job) : null
  const working = busy !== false || pending
  const manifestRows = manifest ? sortManifestRows(manifest) : []
  const readyCount = manifestRows.filter((r) => manifestState(r) === 'ready').length
  // A failure already listed in the open pending list is not listed again below.
  const listedIDs = new Set(listOpen ? manifestRows.map((r) => r.job?.id).filter((id): id is number => id != null) : [])
  const requestClose = () => {
    if (uploading) return
    if (savingBatch && saveAbort.current) saveAbort.current.stop = true
    if (savingBatch) setSavingBatch(false)
    runSeq.current++
    onClose()
  }
  // A CSV keeps the File field free of PDF/photo wording; once picked, the CSV
  // notice is the only pre-Preview message. PDF and photos keep their hint.
  const fileHint = files.length === 0
    ? 'A CSV can list transactions or holdings and is read on the Offbook server. PDF and photos leave this app only after your explicit click below.'
    : files.length > 1 || mode === 'ai'
      ? 'PDF and photos leave this app only after your explicit click below.'
      : null
  const hasObservations = preview?.closing_balance != null || preview?.positions?.some((p) => p.effect != null) === true
  const holdingsFile = mode === 'csv' && !preview?.new_count && hasObservations
  const canSave = !!preview && !preview.assets?.some((a) => a.needs_confirmation) &&
    !preview.asset_types?.some((a) => !a.kind) && (preview.new_count > 0 || hasObservations || !!preview.evidence_count)
  const canEditColumns = !headers && (preview?.headers?.length ?? 0) > 0 && (preview?.samples?.length ?? 0) > 0
  const totals = preview && mode === 'csv' && !holdingsFile ? signTotals(preview) : undefined
  const suspicious = !!totals?.mostlyIn && !!account && isLiabilityType(account.account_type)
  const flipped = flipping ?? !!preview?.mapping?.flip_sign
  const checkSigns = suspicious || flipped
  const flip = {
    flipped,
    disabled: working,
    onFlip: (next: boolean) => {
      setFlipping(next)
      void change({ ...review, flip_signs: !review.flip_signs }, {}).then(() => setFlipping(null))
    },
  }
  const leftOut = preview?.not_listed?.entries.filter((e) => e.leave_out).length ?? 0
  const importLabel = busy === 'commit' ? 'Importing…'
    : !preview ? 'Import'
      : !preview.new_count && preview.changes?.some((change) => !change.blocked) ? 'Save changes'
        : !preview.new_count && !hasObservations && preview.evidence_count ? 'Save evidence'
          : mode === 'ai' && hasObservations ? 'Save statement'
            : holdingsFile ? (preview.positions?.length ? 'Save holdings' : 'Save balance')
              : `Import ${preview.new_count} new`
  const importButton = (
    <button
      type="button"
      onClick={() => void runImport()}
      disabled={working || !canSave}
      className={PRIMARY}
    >
      <UploadCloud size={15} />
      {importLabel}{!busy && leftOut > 0 && `, leave out ${leftOut}`}
    </button>
  )

  return (
    <ModalShell
      size="lg"
      title="Import transactions"
      sub={listOpen ? `${account?.name ?? 'Account'} · ${manifestRows.length} file${manifestRows.length === 1 ? '' : 's'}` : undefined}
      onClose={requestClose}
      closeDisabled={uploading}
      headerExtra={listOpen ? (uploadingBatch && (
        <p role="status" className="mt-2 text-xs text-accent">
          Uploading {Math.min((batchProgress?.done ?? 0) + 1, batchProgress?.total ?? manifestRows.length)} of {batchProgress?.total ?? manifestRows.length}… You can close this window once every file is sent.
        </p>
      )) : phase && <ImportProgress phase={phase} fileName={job?.file_name || file?.name || 'statement'} job={job} leavable={!uploading} />}
    >
      <div className="sheet-body space-y-4">
        {error && (
          <div ref={errorRef} role="alert" className="note note-error">
            {failed && (
              <p className="mb-1 font-medium">
                {file
                  ? `“${file.name}” is still here. Read it again with the button below, or choose another file.`
                  : `Choose “${job.file_name || 'the file'}” again to read it. Offbook does not keep the file.`}
              </p>
            )}
            {error}
            {/administrator|in Settings/.test(error) && (
              <> <Link to="/settings/ai" onClick={requestClose} className="font-medium underline">Open AI settings</Link></>
            )}
          </div>
        )}
        {notice && (
          <div role="status" className="note note-ok">{notice}</div>
        )}

        {outcome ? <ImportOutcome result={outcome} /> : listOpen ? (
          <>
            {manifestRows.length === 0 ? (
              <>
                {listUpdating && <p role="status" className="text-xs text-sub">Updating…</p>}
                <p className="text-sm text-sub">No statements are waiting. Choose files to start a new import.</p>
              </>
            ) : (
              <ImportManifest
                rows={manifestRows}
                history={history?.entries ?? []}
                updating={listUpdating}
                busy={working || uploadingBatch || savingBatch}
                dismissing={dismissing}
                dismissFailed={dismissFailed}
                onOpen={(row) => void openFromList(row)}
                onDismiss={(row) => { if (row.job) void dismissFailure(row.job.id) }}
              />
            )}
          </>
        ) : <>
          <Field label="Account">
            <select
              className={inputClass}
              value={accountID}
              disabled={working || uploadingBatch || savingBatch}
              onChange={(e) => {
                setAccountID(e.target.value)
                loadedAccount.current = null
                skipAutoList.current = false
                setManifest(null)
                setListOpen(false)
                setFromList(false)
                startOver(null)
              }}
            >
              <option value="">(choose an account first)</option>
              {importable.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
            {!accountID && <p className="mt-1 text-xs text-sub">Choose the destination account before selecting a file.</p>}
          </Field>

          <Field
            label="File"
            after={<>
              {fileHint && (
                <p id="import-file-hint" className="mt-1 text-xs text-sub">
                  {fileHint}
                </p>
              )}
              <p aria-hidden="true" className="mt-1 text-xs text-sub">Choose one file, or several, or drop them here.</p>
            </>}
          >
            <FileChooser
              files={files}
              disabled={!accountID || working || uploadingBatch || savingBatch}
              describedBy={fileHint ? 'import-file-hint' : undefined}
              onChoose={(picked) => startOver(picked)}
            />
          </Field>
          {multiple && (
            <section aria-label="Selected files" className="rounded-lg border border-line p-3 text-sm">
              <p className="font-medium text-ink">{files.length} files</p>
              <ul className="mt-1 space-y-0.5 text-xs text-body">
                {files.map((f, i) => (
                  <li key={`${f.name}:${f.size}:${f.lastModified}:${i}`} className="flex justify-between gap-2">
                    <span className="min-w-0 break-words">{f.name}</span>
                    <span className="shrink-0 whitespace-nowrap text-sub">{Math.max(1, Math.round(f.size / 1024))} KB</span>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </>}

        {mode === 'csv' && !multiple && !preview && (file || job) && !phase && !duplicate && (
          <CsvColumnHelp
            key={file ? `${file.name}:${file.size}:${file.lastModified}` : job?.id}
            target={extractionTarget}
            settings={aiSettings}
            loading={aiSettingsLoading}
          />
        )}
        {multiple && !preview && !duplicate && (
          <BatchSendDestination
            files={files}
            accountName={account?.name}
            settings={aiSettings}
            target={extractionTarget}
            loading={aiSettingsLoading}
            error={aiSettingsError}
            onLeave={requestClose}
          />
        )}
        {!multiple && mode === 'ai' && !preview && file && !duplicate && (
          <SendDestination
            file={file}
            accountName={account?.name}
            settings={aiSettings}
            target={extractionTarget}
            loading={aiSettingsLoading}
            error={aiSettingsError}
            onLeave={requestClose}
          />
        )}
        {headers && !phase && (
          <ColumnMapper
            headers={headers}
            samples={samples}
            shape={amountShape}
            mapping={mapping}
            accountCurrency={account?.currency}
            disabled={working}
            onShape={(shape) => changeColumns(() => setAmountShape(shape))}
            onMapping={(next) => changeColumns(() => setMapping(next))}
          />
        )}
        {duplicate && (
          <AlreadyImported
            prior={duplicate.prior}
            disabled={working}
            onShowHistory={() => historyRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' })}
            onReadAgain={() => void read({ ...duplicate.reading, allowDuplicate: true })}
          />
        )}

        {preview && <>
          {preview.ai_failed && (
            <div className="note note-warn">
              <p>
                AI didn’t answer for {preview.ai_failed === 'all' ? 'this file' : 'part of this file'}. {preview.ai_failure} Decide what is marked below, or ask AI again.
              </p>
              {extractionTarget && (
                <div className="mt-2 flex flex-wrap items-center gap-2">
                  <button type="button" onClick={() => void read({ consent: true }, true)} disabled={working} className="btn btn-sm">Ask AI again</button>
                  <SendsTo target={extractionTarget} />
                </div>
              )}
            </div>
          )}
          {mode === 'ai' && <>
            <StatementPreviewHeader result={preview} account={account} />
            {job?.content_hash && <OriginalDocument source={preview.source} url={original.url} error={original.error} onChoose={original.choose} />}
            <StatementChecks issues={visibleStatementIssues(preview)} />
          </>}
          <PreviewResult
            result={preview}
            currency={account?.currency}
            portfolio={!!account && isBrokerage(account)}
            open={openDecisions(preview, review) + (suspicious ? 1 : 0)}
            totals={totals && !checkSigns ? totals : undefined}
          />
          {totals && checkSigns && <SignCheck totals={totals} currency={account?.currency} suspicious={suspicious} {...flip} />}
          <SymbolChanges result={preview} review={review} busy={working} revise={(next) => void change(next)} />
          <AssetTypeChooser types={preview.asset_types ?? []} busy={working} onChoose={chooseAssetType} />
          <StatementAssets result={preview} review={review} busy={working} revise={change} />
          <ImportDecisions result={preview} review={review} account={account} busy={working} revise={change} />
          {preview.not_listed && (
            <fieldset disabled={working} aria-busy={working} className="text-sm">
              <NotOnStatement review={preview.not_listed} currency={account?.currency} onChange={(leave_out) => void change({ ...review, leave_out })} />
            </fieldset>
          )}
          {categoriesFailed && <LoadFailed what="your categories" retry={() => void fetchCategories()} />}
          <PreviewSummary
            result={preview}
            currency={account?.currency}
            originalURL={original.url}
            categories={categories}
            rowCategories={rowCategories}
            disabled={working}
            onCardCategoryChange={chooseRowCategory}
            onActivityChange={chooseActivity}
          />
          <ImportDetails result={preview} review={review} account={account} busy={working} revise={change}>
            {mode === 'csv' && (canEditColumns || (totals && !checkSigns)) && (
              <Fold title="Something read wrong?" open={!preview.new_count && preview.error_count > 0}>
                <div className="space-y-2 py-2.5">
                  <AmountColumns mapping={preview.mapping} />
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                    {canEditColumns && <button type="button" onClick={() => chooseColumns(preview)} className="btn">Edit columns</button>}
                    {!!extractionTarget && job?.dispatch_state === 'not_sent' && <>
                      <button type="button" onClick={() => void read({ consent: true }, true)} disabled={working} className="btn">Read with AI</button>
                      <SendsTo target={extractionTarget} />
                    </>}
                    {totals && !checkSigns && <FlipSigns {...flip} />}
                  </div>
                </div>
              </Fold>
            )}
          </ImportDetails>
          {mode === 'ai' && !preview.closing_balance &&
            ((account && isBrokerage(account)) || (preview.positions?.length ?? 0) > 0) && (
              <p className="text-sm text-body">
                No separate cash balance was verified. The account total will not change your cash balance.
              </p>
            )}
        </>}

        {accountID && (
          <div ref={historyRef}>
            <ImportHistoryList
              entries={history?.entries ?? null}
              failed={(history?.failed ?? []).filter((j) => !listedIDs.has(j.id))}
              loadFailed={history?.loadFailed ?? false}
              currency={account?.currency}
              onUndone={handleUndone}
              onRefresh={refreshHistory}
              onResume={resumeJob}
              onDismiss={(job) => void dismissFailure(job.id)}
              dismissing={dismissing}
              dismissFailed={dismissFailed}
              busy={working || !!outcome}
            />
          </div>
        )}
      </div>

      <div className="sheet-foot justify-between!">
        <span className="text-xs text-sub">
          {listOpen
            ? (uploadingBatch ? `Uploading ${Math.min((batchProgress?.done ?? 0) + 1, batchProgress?.total ?? manifestRows.length)} of ${batchProgress?.total ?? manifestRows.length}…`
              : savingBatch ? 'Saving statements…'
                : readyCount > 0 ? `${readyCount} Ready` : '')
            : phase ? `${PHASE_LABEL[phase]}…` : preview ? readCount(preview) : ''}
        </span>
        {outcome ? <button type="button" onClick={onClose} className={PRIMARY}>Done</button> : listOpen ? (
          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              onClick={() => { setListOpen(false); setError(null); setNotice(null); skipAutoList.current = true }}
              disabled={uploadingBatch || savingBatch}
              className="btn"
            >
              Add files
            </button>
            <button type="button" onClick={requestClose} disabled={uploadingBatch} className="btn">Close</button>
            <button
              type="button"
              onClick={() => void importReady()}
              disabled={readyCount === 0 || savingBatch || uploadingBatch || busy !== false}
              className={PRIMARY}
            >
              <UploadCloud size={15} />
              {savingBatch ? 'Importing…' : `Import ${readyCount} statement${readyCount === 1 ? '' : 's'}`}
            </button>
          </div>
        ) : (
          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              onClick={fromList ? returnToList : requestClose}
              disabled={uploading || savingBatch}
              className="btn"
            >
              {fromList ? 'Back to list' : preview || pending ? 'Close' : 'Cancel'}
            </button>
            {(preview || headers) && job && (
              <button
                type="button"
                onClick={() => void discardPreview()}
                disabled={working || savingBatch}
                className="btn btn-quiet-danger"
              >
                {busy === 'discard' ? 'Discarding…' : 'Discard preview'}
              </button>
            )}
            {multiple ? (
              <button
                type="button"
                onClick={() => void sendBatch()}
                disabled={working || uploadingBatch || !accountID || aiSettingsLoading || (batchNeedsAI && !extractionTarget)}
                className={PRIMARY}
              >
                <Sparkles size={15} />
                {uploadingBatch ? 'Sending…' : batchSendLabel(files.length, extractionTarget?.host, batchNeedsAI)}
              </button>
            ) : preview ? importButton : mode === 'ai' ? (
              <button type="button" onClick={() => void read({ consent: true })} disabled={working || !file || !extractionTarget} className={PRIMARY}>
                <Sparkles size={15} />
                {phase ? `${PHASE_LABEL[phase]}…` : 'Send & preview'}
              </button>
            ) : <>
              {extractionTarget && (
                <button type="button" onClick={() => void read({ consent: false })} disabled={working || !canRead} className="btn">
                  Preview without AI
                </button>
              )}
              <button type="button" onClick={() => void read({ consent: true })} disabled={working || !canRead} className={PRIMARY}>
                {phase ? `${PHASE_LABEL[phase]}…` : 'Preview'}
              </button>
            </>}
          </div>
        )}
      </div>
    </ModalShell>
  )
}

const PRIMARY = 'btn btn-primary'

// jobMessage is what the owner has to know before going on with a job.
function jobMessage(job?: ImportJob): string | null {
  if (job?.status === 'failed') return jobFailureMessage(job)
  return job?.columns ? openColumnsMessage(job.columns) : null
}

const shapeOf = (mapping?: Partial<ColumnMapping>): AmountShape => (mapping?.debit || mapping?.credit ? 'split' : 'single')

// mappingFields leaves out the columns that are not set.
// SendsTo names the destination next to a button that sends the file.
const SendsTo = ({ target }: { target: GlobalAIUseCase }) =>
  <span className="text-xs text-sub">Sends the redacted lines to {target.connection_name || 'the configured connection'}.</span>

const mappingFields = (mapping: Partial<ColumnMapping> = {}): Partial<ColumnMapping> =>
  Object.fromEntries(Object.entries(mapping).filter(([, value]) => !!value))

// ownChoices are the answers that stay right when a CSV is read once more.
function ownChoices({ symbols, asset_kinds, activities, flip_signs }: ImportReview): ImportReview {
  return Object.fromEntries(Object.entries({ symbols, asset_kinds, activities, flip_signs }).filter(([, value]) => !!value))
}

function readCount({ total_rows, positions = [] }: ImportResult): string {
  const holdings = `${positions.length} holding${positions.length === 1 ? '' : 's'}`
  if (positions.length > 0 && total_rows === 0) return `${holdings} read`
  const rows = `${total_rows} row${total_rows === 1 ? '' : 's'}`
  return positions.length > 0 ? `${rows} and ${holdings} read` : `${rows} read`
}


function batchSendLabel(count: number, host: string | undefined, needsAI: boolean): string {
  const noun = `${count} file${count === 1 ? '' : 's'}`
  if (!needsAI) return `Preview ${noun} on this server`
  return host ? `Send ${noun} to ${host}` : `Send ${noun}`
}

function visibleStatementIssues(preview: ImportResult) {
  const issues = preview.statement?.issues ?? []
  if (preview.reconciled !== true || preview.totals_prove_rows !== true) return issues
  return issues.filter((issue) => !HIDDEN_WHEN_PROVEN.has(issue.code))
}

function serverManifestRows(activity: ImportActivity): ManifestRow[] {
  // The server lists only failures that still need the owner; dismissed,
  // retried and expired ones are not returned.
  const jobs = [...activity.active, ...activity.failed]
  return jobs.map((job) => ({
    key: `job-${job.id}`,
    fileName: job.file_name || `${job.source.toUpperCase()} import`,
    job,
  }))
}

function mergeManifestRows(server: ManifestRow[], local: ManifestRow[]): ManifestRow[] {
  const localByKey = new Map(local.map((row) => [row.key, row]))
  const serverIds = new Set(server.map((row) => row.job?.id).filter((id): id is number => id != null))
  const merged = server
    .filter((row, index, all) => all.findIndex((other) => other.key === row.key) === index)
    .map((row) => {
      const old = localByKey.get(row.key)
      return old ? { ...row, local: old.local, localReason: old.localReason } : row
    })
  for (const row of local) {
    if (server.some((s) => s.key === row.key)) continue
    if (row.job && serverIds.has(row.job.id)) continue
    if (row.local || row.localReason) merged.push(row)
  }
  return merged
}
