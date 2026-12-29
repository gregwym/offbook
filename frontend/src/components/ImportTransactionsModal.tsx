import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Sparkles, UploadCloud } from 'lucide-react'
import { ImportError, ImportUnmappableError, commitImportJob, discardImportJob, extractStatement, getImportJob, importTransactions, listImportActivity } from '../api/imports'
import { getGlobalAISettings } from '../api/aiSettings'
import { listCategories } from '../api/categories'
import { isBrokerage } from '../lib/accountActions'
import { isLiabilityType, type Account } from '../types/account'
import type { GlobalAISettings } from '../types/aiSettings'
import type { ColumnMapping, ImportActivity, ImportHistoryEntry, ImportJob, ImportResult, ImportReview, ImportRowCategories, PriorImport, SampleRow, SymbolRename } from '../types/transaction'
import type { PickerCategory } from './CategoryPicker'
import { Fold, ImportDecisions, ImportDetails } from './ImportDecisions'
import { LoadFailed } from './LoadFailed'
import { ModalShell } from './ModalShell'
import { AssetTypeChooser } from './import/AssetTypeChooser'
import { ColumnMapper, type AmountShape } from './import/ColumnMapper'
import { CsvColumnHelp } from './import/CsvColumnHelp'
import { AlreadyImported, MatchesEarlierImport } from './import/DuplicateNotices'
import { FileChooser } from './import/FileChooser'
import { ImportHistoryList } from './import/ImportHistoryList'
import { ImportOutcome } from './import/ImportOutcome'
import { ImportProgress } from './import/ImportProgress'
import { NotOnStatement } from './import/NotOnStatement'
import { OriginalDocument } from './import/OriginalDocument'
import { PreviewResult } from './import/PreviewResult'
import { PreviewSummary } from './import/PreviewSummary'
import { SendDestination } from './import/SendDestination'
import { AmountColumns, FlipSigns, SignCheck } from './import/SignCheck'
import { StatementAssets } from './import/StatementAssets'
import { StatementChecks } from './import/StatementChecks'
import { StatementPreviewHeader } from './import/StatementPreviewHeader'
import { SymbolChanges } from './import/SymbolChanges'
import { PHASE_LABEL, csvErrMsg, errMsg, fileMode, importErrMsg, isUnread, jobFailureMessage, jobPhase, sendErrMsg } from './import/importFile'
import { openDecisions } from './import/decisions'
import { signTotals } from './import/signTotals'
import { Field } from './Field'
import { inputClass } from './fieldStyles'
import { keptOriginal, useOriginalDocument } from './import/useOriginalDocument'

type Props = {
  accounts: Account[]
  // Preselect this account when opened from a per-account affordance.
  initialAccountID?: number
  // Open on this reading: its progress, its preview or why it failed.
  initialJob?: ImportJob
  onClose: () => void
  // Called after a successful commit so the caller can refresh its list.
  onImported: (result: ImportResult) => void
  // Called after an import is undone so the caller can refresh its list.
  onUndone?: () => void
}

type History = ImportActivity & { accountID: string; loadFailed: boolean }

// ImportTransactionsModal drives statement import. A CSV is parsed directly. A
// PDF or photo is read by the configured AI after an explicit Send & preview
// click; that preview can be resumed, imported, discarded or undone. Notices
// about a preview inform the owner and never disable Import.
export function ImportTransactionsModal({ accounts, initialAccountID, initialJob, onClose, onImported, onUndone }: Props) {
  const [accountID, setAccountID] = useState(initialAccountID ? String(initialAccountID) : '')
  const [file, setFile] = useState<File | null>(() => keptOriginal(initialJob))
  const [preview, setPreview] = useState<ImportResult | null>(initialJob?.preview ?? null)
  const [outcome, setOutcome] = useState<ImportResult | null>(null)
  const [review, setReview] = useState<ImportReview>({})
  // What AI chose. The review also holds the owner's choices.
  const [aiRead, setAIRead] = useState<AIRead>(NOT_READ)
  const [rowCategories, setRowCategories] = useState<ImportRowCategories>({})
  const [categories, setCategories] = useState<PickerCategory[]>([])
  const [categoriesFailed, setCategoriesFailed] = useState(false)
  const [job, setJob] = useState<ImportJob | null>(initialJob ?? null)
  const [busy, setBusy] = useState<false | 'preview' | 'extract' | 'commit' | 'discard'>(false)
  const [uploaded, setUploaded] = useState(false)
  // The owner allowed a second import of the chosen file.
  const [again, setAgain] = useState(false)
  const [error, setError] = useState<string | null>(initialJob?.status === 'failed' ? jobFailureMessage(initialJob) : null)
  const [notice, setNotice] = useState<string | null>(null)
  const [duplicate, setDuplicate] = useState<{ prior: PriorImport | null } | null>(null)
  const [historyVersion, setHistoryVersion] = useState(0)
  const [historyState, setHistoryState] = useState<History | null>(null)
  const [aiSettings, setAiSettings] = useState<GlobalAISettings | null>(null)
  const [aiSettingsLoading, setAiSettingsLoading] = useState(true)
  const [aiSettingsError, setAiSettingsError] = useState<string | null>(null)
  const historyRef = useRef<HTMLDivElement | null>(null)
  const errorRef = useRef<HTMLDivElement | null>(null)
  const [headers, setHeaders] = useState<string[] | null>(null)
  const [samples, setSamples] = useState<SampleRow[]>([])
  const [mapping, setMapping] = useState<Partial<ColumnMapping>>({})
  const [amountShape, setAmountShape] = useState<AmountShape>('single')
  const [flipSign, setFlipSign] = useState(false)
  // A preview that stopped at the columns has not read the lines yet, so the
  // next one still can.
  const [linesUnread, setLinesUnread] = useState(false)
  // runSeq invalidates a preview response when the file, account or dialog
  // changed while it was in flight, so old samples or rows cannot land on a
  // new selection.
  const runSeq = useRef(0)
  useEffect(() => () => { runSeq.current++ }, [])

  const account = useMemo(() => accounts.find((a) => String(a.id) === accountID), [accounts, accountID])
  const mode: 'csv' | 'ai' = preview
    ? (preview.source === 'pdf' || preview.source === 'photo' ? 'ai' : 'csv')
    : file ? fileMode(file) : job ? 'ai' : 'csv'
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

  const loadCategories = useCallback(() => listCategories()
    .then((list) => {
      setCategories(list.map((c) => ({ id: c.id, name: c.name, parent_id: c.parent_id })))
      setCategoriesFailed(false)
    })
    .catch(() => setCategoriesFailed(true)), [])
  useEffect(() => { void loadCategories() }, [loadCategories])

  useEffect(() => {
    if (!accountID) return
    let cancelled = false
    listImportActivity(Number(accountID))
      .then((activity) => { if (!cancelled) setHistoryState({ accountID, ...activity, loadFailed: false }) })
      .catch(() => { if (!cancelled) setHistoryState({ accountID, entries: [], active: [], failed: [], loadFailed: true }) })
    return () => { cancelled = true }
  }, [accountID, historyVersion])

  const handleUndone = (entry: ImportHistoryEntry) => {
    setHistoryState((h) => h && {
      ...h,
      entries: h.entries.map((e) => (e.job_id === entry.job_id ? entry : e)),
    })
    setPreview((p) => (p ? { ...p, duplicate_of: undefined } : p))
    refreshHistory()
    onUndone?.()
  }

  // A changed column choice invalidates an in-flight preview as well as any
  // preview already shown, so an older response can never enable Import.
  const changeColumns = (apply: () => void) => {
    runSeq.current++
    apply()
    // Activity choices belong to the old column mapping and must be rechecked.
    setReview((r) => {
      if (!r.activities) return r
      const rest = { ...r }
      delete rest.activities
      return rest
    })
    setAIRead((read) => ({ ...read, activities: {} }))
    if (preview && mode === 'csv') setPreview(null)
    if (busy === 'preview') setBusy(false)
  }

  // show replaces the preview; choices made on an earlier one never carry over.
  const show = (nextJob: ImportJob | null, nextPreview: ImportResult | null) => {
    setJob(nextJob)
    setPreview(nextPreview)
    setReview({})
    setAIRead(NOT_READ)
    setRowCategories({})
  }
  const clearMessages = () => {
    setError(null)
    setNotice(null)
    setDuplicate(null)
  }
  const startOver = (f: File | null) => {
    runSeq.current++
    setFile(f)
    setAgain(false)
    show(null, null)
    clearMessages()
    setHeaders(null)
    setSamples([])
    setMapping({})
    setAmountShape('single')
    setFlipSign(false)
    setLinesUnread(false)
  }

  // finish closes after a complete import and stays to list anything left out.
  const finish = (result: ImportResult) => {
    onImported(result)
    if (result.rows?.some(isUnread) || result.positions?.some(isUnread)) {
      startOver(null)
      setOutcome(result)
      refreshHistory()
    } else {
      onClose()
    }
  }

  const fillMapping = (next: Partial<ColumnMapping>) => {
    setMapping({
      date: next.date ?? '', amount: next.amount ?? '',
      debit: next.debit || undefined, credit: next.credit || undefined,
      description: next.description ?? '', balance: next.balance || undefined,
      date_format: next.date_format || undefined,
      activity: next.activity || undefined, symbol: next.symbol || undefined, quantity: next.quantity || undefined,
      currency: next.currency || undefined, currency_code: next.currency_code || undefined,
    })
    setAmountShape(next.debit || next.credit ? 'split' : 'single')
    setFlipSign(!!next.flip_sign)
  }

  const requestMapping = (): Partial<ColumnMapping> | undefined => {
    const base = {
      date: mapping.date, description: mapping.description, balance: mapping.balance,
      date_format: mapping.date_format, activity: mapping.activity, symbol: mapping.symbol, quantity: mapping.quantity,
      currency: mapping.currency, currency_code: mapping.currency_code,
      flip_sign: flipSign,
    }
    if (!headers) return flipSign ? { ...base, flip_sign: true } : undefined
    return amountShape === 'single'
      ? { ...base, amount: mapping.amount }
      : { ...base, debit: mapping.debit, credit: mapping.credit }
  }

  const compactReview = (): ImportReview | undefined => {
    const next: ImportReview = {}
    if (review.symbols && Object.keys(review.symbols).length) next.symbols = review.symbols
    if (review.asset_kinds && Object.keys(review.asset_kinds).length) next.asset_kinds = review.asset_kinds
    if (review.activities && Object.keys(review.activities).length) next.activities = review.activities
    return Object.keys(next).length ? next : undefined
  }

  const runCSV = async (commit: boolean, override?: Partial<ColumnMapping>, opts?: { localOnly?: boolean }): Promise<boolean> => {
    if (!file) return false
    const mapped = !!mapping.date && !!mapping.description &&
      (amountShape === 'single' ? !!mapping.amount : !!mapping.debit || !!mapping.credit)
    if (!commit && !override && headers && !mapped) {
      setError('Map the date, amount and description columns first.')
      return false
    }
    // The Preview click consents to AI help (columns and, when needed, what the
    // lines and symbols mean). If it stopped at the columns, AI reads the lines
    // once these are chosen. Local-only, flip signs, re-preview and commit
    // requests never ask AI.
    const askAI = !commit && !override && !opts?.localOnly && (!headers || linesUnread) && !preview &&
      !!extractionTarget && !!aiSettings
    const carried = !commit && (!!preview || !!override) ? compactReview() : undefined
    const seq = ++runSeq.current
    setError(null)
    setBusy(commit ? 'commit' : 'preview')
    try {
      const result = await importTransactions(Number(accountID), file, {
        commit,
        review: commit && preview?.version
          ? { ...review, version: preview.version }
          : carried,
        mapping: commit ? preview?.mapping : override ?? requestMapping(),
        rowCategories: commit ? rowCategories : undefined,
        aiMapping: askAI && !headers,
        aiActivity: askAI,
        configVersion: askAI ? aiSettings?.version : undefined,
      })
      if (seq !== runSeq.current) return false
      if (commit) {
        finish(result)
        return true
      }
      show(null, result)
      // The preview counts what AI chose, so the review has to say it too.
      const read = readFromResult(result)
      setAIRead(carried ? {
        activities: { ...aiRead.activities, ...read.activities },
        kinds: { ...aiRead.kinds, ...read.kinds },
        renames: read.renames.length ? read.renames : aiRead.renames,
        failed: aiRead.failed,
      } : read)
      const nextReview: ImportReview = {}
      const symbols = { ...carried?.symbols, ...Object.fromEntries(read.renames.filter((r) => r.merged).map((r) => [r.symbol, r.to])) }
      const kinds = { ...carried?.asset_kinds, ...read.kinds }
      const activities = { ...carried?.activities, ...read.activities }
      if (Object.keys(symbols).length) nextReview.symbols = symbols
      if (Object.keys(kinds).length) nextReview.asset_kinds = kinds
      if (Object.keys(activities).length) nextReview.activities = activities
      setReview(nextReview)
      setSamples(result.samples ?? [])
      setFlipSign(!!result.mapping?.flip_sign)
      return true
    } catch (err) {
      if (seq !== runSeq.current) return false
      if (err instanceof ImportUnmappableError) {
        show(null, null)
        setHeaders(err.headers)
        setSamples(err.samples)
        setLinesUnread(askAI && err.aiStatus !== 'unavailable' && err.aiStatus !== 'target_changed')
        if (err.mapping) {
          fillMapping(err.mapping)
        } else if (!headers) {
          setMapping({})
          setAmountShape('single')
          setFlipSign(false)
        }
        setError(err.missing.length === 1 && err.missing[0] === 'currency'
          ? 'This file shows more than one currency, or another one than the account. Choose below which currency its amounts are in.'
          : err.aiStatus === 'uncertain'
          ? "AI wasn't sure about every column. Check the rows from your file and choose the remaining columns below."
          : err.aiStatus === 'unavailable' || err.aiStatus === 'target_changed'
            ? "AI help isn't available right now. Choose the columns below using the rows from your file; uncertain activities can be chosen in the preview."
            : "Couldn't auto-detect columns — map them below.")
      } else {
        setError(csvErrMsg(err))
      }
      return false
    } finally {
      if (seq === runSeq.current) setBusy(false)
    }
  }

  // editMapping opens the column chooser on the preview the owner is looking
  // at, with rows of the file still visible to compare against.
  const editMapping = (result: ImportResult) => {
    if (!result.headers?.length) return
    setHeaders(result.headers)
    setSamples(result.samples ?? [])
    fillMapping(result.mapping)
  }

  const receiveJob = useCallback((next: ImportJob) => {
    setJob(next)
    if (next.status === 'processing') return
    if (next.status === 'extracted' && next.preview) setPreview(next.preview)
    if (next.status === 'failed') {
      if (next.error_code === 'target_changed') void loadAISettings()
      setError(jobFailureMessage(next))
    }
    setHistoryVersion((v) => v + 1)
  }, [loadAISettings])

  // Send the document only after the explicit click. The request names the
  // destination shown on screen, so a changed one is shown again first.
  const runExtract = async (allowDuplicate = again) => {
    if (!file || !aiSettings || !extractionTarget) return
    setAgain(allowDuplicate)
    clearMessages()
    show(null, null)
    setUploaded(false)
    setBusy('extract')
    try {
      receiveJob(await extractStatement(Number(accountID), file, {
        configVersion: aiSettings.version,
        consent: true,
        allowDuplicate,
        onUploaded: () => setUploaded(true),
      }))
    } catch (err) {
      const code = err instanceof ImportError ? err.code : undefined
      if (err instanceof ImportError && code === 'DUPLICATE_STATEMENT') {
        setDuplicate({ prior: (err.data as { prior?: PriorImport } | undefined)?.prior ?? null })
        return
      }
      if (code === 'AI_TARGET_CHANGED' || code === 'AI_IMPORT_UNAVAILABLE') await loadAISettings()
      setError(code === 'AI_TARGET_CHANGED'
        ? 'AI settings changed before sending. Nothing was sent; review the updated destination and click Send & preview again.'
        : await sendErrMsg(err, file))
    } finally {
      setBusy(false)
    }
  }

  // Poll only while this dialog is open and the job is processing; reading its
  // state never sends the document again.
  const pollingID = job?.status === 'processing' ? job.id : null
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
    timer = window.setTimeout(() => void tick(), 350)
    return () => {
      live = false
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [pollingID, receiveJob])

  const resumeJob = (active: ImportJob) => {
    startOver(keptOriginal(active))
    if (active.account_id) setAccountID(String(active.account_id))
    // A copy, so that the same failure opened twice comes into view twice.
    show({ ...active }, active.preview ?? null)
    if (active.status === 'failed') setError(jobFailureMessage(active))
  }

  const revise = async (next: ImportReview, choices = rowCategories): Promise<boolean> => {
    if (busy || !preview || (!job && !file)) return false
    const seq = ++runSeq.current
    setBusy('preview')
    setError(null)
    try {
      const result = job
        ? await commitImportJob(job.id, { ...next, preview: true }, choices)
        : await importTransactions(Number(accountID), file!, { mapping: preview.mapping, review: next, rowCategories: choices })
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
  }

  const chooseRowCategory = (rowKey: string, value: string) => {
    if (!value) return
    const previous = rowCategories
    const next = { ...rowCategories, [rowKey]: Number(value) }
    setRowCategories(next)
    void revise(review, next).then((ok) => { if (!ok) setRowCategories(previous) })
  }

  const chooseAssetType = (symbol: string, kind: string) => {
    if (!kind) return
    void revise({ ...review, asset_kinds: { ...review.asset_kinds, [symbol]: kind } })
  }

  const chooseActivity = (line: number, activity: string) => {
    if (!activity) return
    void revise({ ...review, activities: { ...(review.activities ?? {}), [line]: activity } })
  }

  const runCommitJob = async () => {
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
        setError('This statement was already imported, from another tab or an earlier attempt. It’s listed in the import history below.')
        return
      }
      if (code === 'REVIEW_CHANGED' || code === 'DIFFERENCE_CHANGED') {
        const refreshed = await getImportJob(job.id).catch(() => null)
        if (refreshed) {
          show(refreshed, refreshed.preview ?? preview)
          setError('The ledger changed after this preview was read. We recalculated it without calling the model; review the differences and confirm again.')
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
      show(null, null)
      setNotice('Preview discarded. Nothing was posted to your ledger.')
      refreshHistory()
    } catch (err) {
      setError(importErrMsg(err))
    } finally {
      setBusy(false)
    }
  }

  const uploading = busy === 'extract'
  const phase = uploading ? (uploaded ? 'reading' : 'uploading') : job?.status === 'processing' ? jobPhase(job) : null
  const working = busy !== false || job?.status === 'processing'
  const requestClose = () => {
    if (uploading) return
    runSeq.current++
    onClose()
  }
  // A CSV keeps the File field free of PDF/photo wording; once picked, the CSV
  // notice is the only pre-Preview message. PDF and photos keep their hint.
  const fileHint = !file
    ? 'A CSV can list transactions or holdings and is processed on the Offbook server. PDF and photos leave this app only after your explicit click below.'
    : mode === 'ai'
      ? 'PDF and photos leave this app only after your explicit click below.'
      : null
  const hasObservations = preview?.closing_balance != null || preview?.positions?.some((p) => p.effect != null) === true
  const holdingsFile = mode === 'csv' && !preview?.new_count && hasObservations
  const canSave = !!preview && !preview.assets?.some((a) => a.needs_confirmation) &&
    !preview.asset_types?.some((a) => !a.kind) && (preview.new_count > 0 || hasObservations || !!preview.evidence_count)
  const localAction = headers ? 'Preview without AI' : 'Map columns locally'
  const canEditColumns = !headers && (preview?.headers?.length ?? 0) > 0 && (preview?.samples?.length ?? 0) > 0
  const totals = preview && mode === 'csv' && !holdingsFile ? signTotals(preview) : undefined
  const suspicious = !!totals?.mostlyIn && !!account && isLiabilityType(account.account_type)
  const checkSigns = suspicious || flipSign
  const flip = {
    flipped: flipSign,
    disabled: working,
    onFlip: (next: boolean) => {
      setFlipSign(next)
      setRowCategories({})
      void runCSV(false, { ...preview?.mapping, flip_sign: next }).then((ok) => {
        if (!ok) setFlipSign(!next)
      })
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
      onClick={() => void (mode === 'csv' ? runCSV(true) : runCommitJob())}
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
      onClose={requestClose}
      closeDisabled={uploading}
      headerExtra={phase && <ImportProgress phase={phase} fileName={job?.file_name || file?.name || 'statement'} job={job} leavable={!uploading} />}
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

        {outcome ? <ImportOutcome result={outcome} /> : <>
          <Field label="Account">
            <select
              className={inputClass}
              value={accountID}
              disabled={working}
              onChange={(e) => {
                setAccountID(e.target.value)
                startOver(null)
              }}
            >
              <option value="">(choose an account first)</option>
              {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
            {!accountID && <p className="mt-1 text-xs text-sub">Choose the destination account before selecting a file.</p>}
          </Field>

          <Field
            label="File"
            after={fileHint && (
              <p id="import-file-hint" className="mt-1 text-xs text-sub">
                {fileHint}
              </p>
            )}
          >
            <FileChooser
              file={file}
              disabled={!accountID || working}
              describedBy={fileHint ? 'import-file-hint' : undefined}
              onChoose={startOver}
            />
          </Field>
        </>}

        {mode === 'csv' && !preview && file && !duplicate && (!headers || linesUnread) && (
          <CsvColumnHelp
            key={`${file.name}:${file.size}:${file.lastModified}`}
            target={extractionTarget}
            settings={aiSettings}
            loading={aiSettingsLoading}
            localAction={localAction}
          />
        )}
        {mode === 'ai' && !preview && file && !duplicate && (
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
        {headers && (
          <ColumnMapper
            headers={headers}
            samples={samples}
            shape={amountShape}
            mapping={mapping}
            accountCurrency={account?.currency}
            disabled={busy === 'commit' || busy === 'discard'}
            onShape={(shape) => changeColumns(() => setAmountShape(shape))}
            onMapping={(next) => changeColumns(() => setMapping(next))}
          />
        )}
        {duplicate && (
          <AlreadyImported
            prior={duplicate.prior}
            disabled={working}
            onShowHistory={() => historyRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' })}
            onExtractAgain={() => void runExtract(true)}
          />
        )}

        {preview && <>
          {preview.duplicate_of && <MatchesEarlierImport prior={preview.duplicate_of} />}
          {aiRead.failed && (
            <p className="note note-warn">
              AI didn’t answer for {aiRead.failed === 'all' ? 'this file' : 'part of this file'}: decide what is marked below, or choose the file again to ask once more.
            </p>
          )}
          {mode === 'ai' && <>
            <StatementPreviewHeader result={preview} account={account} />
            {job?.content_hash && <OriginalDocument source={preview.source} url={original.url} error={original.error} onChoose={original.choose} />}
            <StatementChecks issues={preview.statement?.issues ?? []} />
          </>}
          <PreviewResult
            result={preview}
            currency={account?.currency}
            portfolio={!!account && isBrokerage(account)}
            open={openDecisions(preview, review) + (suspicious ? 1 : 0)}
            totals={totals && !checkSigns ? totals : undefined}
          />
          {totals && checkSigns && <SignCheck totals={totals} currency={account?.currency} suspicious={suspicious} {...flip} />}
          <SymbolChanges result={preview} review={review} pairs={aiRead.renames} busy={working} revise={(next) => void revise(next)} />
          <AssetTypeChooser types={preview.asset_types ?? []} fromAI={aiRead.kinds} busy={working} onChoose={chooseAssetType} />
          <StatementAssets result={preview} review={review} busy={working} revise={revise} />
          <ImportDecisions result={preview} review={review} account={account} busy={working} revise={revise} />
          {preview.not_listed && (
            <fieldset disabled={working} aria-busy={working} className="text-sm">
              <NotOnStatement review={preview.not_listed} currency={account?.currency} onChange={(leave_out) => void revise({ ...review, leave_out })} />
            </fieldset>
          )}
          {categoriesFailed && <LoadFailed what="your categories" retry={() => void loadCategories()} />}
          <PreviewSummary
            result={preview}
            currency={account?.currency}
            originalURL={original.url}
            categories={categories}
            rowCategories={rowCategories}
            aiActivities={aiRead.activities}
            disabled={working}
            onCardCategoryChange={chooseRowCategory}
            onActivityChange={chooseActivity}
          />
          <ImportDetails result={preview} review={review} account={account} busy={working} revise={revise}>
            {mode === 'csv' && (canEditColumns || (totals && !checkSigns)) && (
              <Fold title="Something read wrong?" open={!preview.new_count && preview.error_count > 0}>
                <div className="space-y-2 py-2.5">
                  <AmountColumns mapping={preview.mapping} />
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                    {canEditColumns && <button type="button" onClick={() => editMapping(preview)} className="btn">Edit columns</button>}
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
              active={history?.active ?? null}
              failed={history?.failed ?? []}
              loadFailed={history?.loadFailed ?? false}
              currency={account?.currency}
              onUndone={handleUndone}
              onRefresh={refreshHistory}
              onResume={resumeJob}
              busy={working || !!outcome}
            />
          </div>
        )}
      </div>

      <div className="sheet-foot justify-between!">
        <span className="text-xs text-sub">
          {phase ? `${PHASE_LABEL[phase]}…` : preview ? readCount(preview) : ''}
        </span>
        {outcome ? <button type="button" onClick={onClose} className={PRIMARY}>Done</button> : (
          <div className="flex flex-wrap gap-2">
            <button type="button" onClick={requestClose} disabled={uploading} className="btn">
              {preview || job?.status === 'processing' ? 'Close' : 'Cancel'}
            </button>
            {mode === 'csv' ? <>
              {!preview && (!headers || linesUnread) && extractionTarget && (
                <button
                  type="button"
                  onClick={() => void runCSV(false, undefined, { localOnly: true })}
                  disabled={working || !file}
                  className="btn"
                >
                  {localAction}
                </button>
              )}
              <button
                type="button"
                onClick={() => void runCSV(false)}
                disabled={working || !file}
                className="btn btn-tint"
              >
                {busy === 'preview' ? 'Previewing…' : 'Preview'}
              </button>
              {importButton}
            </> : preview ? <>
              <button
                type="button"
                onClick={() => void discardPreview()}
                disabled={working || !job}
                className="btn btn-quiet-danger"
              >
                {busy === 'discard' ? 'Discarding…' : 'Discard preview'}
              </button>
              {importButton}
            </> : (
              <button type="button" onClick={() => void runExtract()} disabled={working || !file || !extractionTarget} className={PRIMARY}>
                <Sparkles size={15} />
                {phase ? `${PHASE_LABEL[phase]}…` : 'Send & preview'}
              </button>
            )}
          </div>
        )}
      </div>
    </ModalShell>
  )
}

const PRIMARY = 'btn btn-primary'

// AIRead is what AI read of a CSV: activities by line, asset types by symbol
// and the symbols that are one security.
type AIRead = { activities: Record<number, string>; kinds: Record<string, string>; renames: SymbolRename[]; failed?: ImportResult['ai_failed'] }

const NOT_READ: AIRead = { activities: {}, kinds: {}, renames: [] }

function readFromResult(result: ImportResult): AIRead {
  const read: AIRead = { activities: {}, kinds: {}, renames: (result.renames ?? []).filter((r) => r.from_ai), failed: result.ai_failed }
  for (const row of result.rows ?? []) {
    if (row.activity_from_ai && row.activity) read.activities[row.line] = row.activity
  }
  for (const asset of result.asset_types ?? []) {
    if (asset.from_ai && asset.kind) read.kinds[asset.symbol] = asset.kind
  }
  return read
}

function readCount({ total_rows, positions = [] }: ImportResult): string {
  const holdings = `${positions.length} holding${positions.length === 1 ? '' : 's'}`
  if (positions.length > 0 && total_rows === 0) return `${holdings} read`
  const rows = `${total_rows} row${total_rows === 1 ? '' : 's'}`
  return positions.length > 0 ? `${rows} and ${holdings} read` : `${rows} read`
}
