import { apiClient, type ApiItem, type ApiList } from './client'
import type {
  ColumnMapping,
  ImportReview,
  ImportRowCategories,
  ImportHistoryEntry,
  ImportActivity,
  ImportJob,
  ImportResult,
  SampleRow,
} from '../types/transaction'

// ImportUnmappableError is thrown when the backend couldn't auto-detect the
// required columns (code IMPORT_UNMAPPABLE). It carries the source headers,
// the unmatched fields and a few aligned data records so the UI can
// render manual column pickers beside the original values.
export class ImportUnmappableError extends Error {
  headers: string[]
  missing: string[]
  samples: SampleRow[]
  // mapping is the trusted part of an AI suggestion, when one was tried.
  mapping?: Partial<ColumnMapping>
  // aiStatus says how an automatic mapping attempt ended: uncertain, unavailable or target_changed.
  aiStatus?: string
  constructor(
    message: string,
    headers: string[],
    missing: string[],
    samples: SampleRow[] = [],
    mapping?: Partial<ColumnMapping>,
    aiStatus?: string,
  ) {
    super(message)
    this.name = 'ImportUnmappableError'
    this.headers = headers
    this.missing = missing
    this.samples = samples
    this.mapping = mapping
    this.aiStatus = aiStatus
  }
}

// ImportError carries the backend machine code (e.g. AI_IMPORT_UNAVAILABLE,
// IMPORT_UNSUPPORTED_TYPE) so the modal can branch — e.g. prompt the user to
// add a provider key in Settings rather than just showing a raw message.
export class ImportError extends Error {
  code: string
  data?: unknown
  constructor(message: string, code: string, data?: unknown) {
    super(message)
    this.name = 'ImportError'
    this.code = code
    this.data = data
  }
}

function asImportError(err: unknown): never {
  const body = (err as { response?: { data?: { code?: string; error?: string; data?: unknown } } })?.response?.data
  if (body?.code) {
    throw new ImportError(body.error ?? 'Import failed', body.code, body.data ?? body)
  }
  throw err
}

// listImportActivity returns committed history, resumable work and failed
// attempts separately. Only committed rows can be undone.
export async function listImportActivity(accountID: number): Promise<ImportActivity> {
  const res = await apiClient.get<ApiList<ImportHistoryEntry> & { active?: ImportJob[]; failed?: ImportJob[] }>('/imports', { params: { account_id: accountID } })
  return { entries: res.data.data, active: res.data.active ?? [], failed: res.data.failed ?? [] }
}

// undoImport removes the rows a committed import created (IMP-01). The
// returned entry carries undone_at / rows_undone.
export async function undoImport(jobID: number, review?: ImportReview): Promise<ImportHistoryEntry> {
  const res = await apiClient.post<ApiItem<ImportHistoryEntry>>(`/imports/${jobID}/undo`, review)
  return res.data.data
}

// extractStatement starts one extraction job for the exact global target the
// user saw. Consent is never implicit: the modal only calls this after the
// explicit Send & preview click, and sends the config version bound to it.
export async function extractStatement(
  accountID: number,
  file: File,
  opts: {
    configVersion: string
    allowDuplicate?: boolean
    consent: boolean
    // The whole file has left this device; the server is reading it now.
    onUploaded?: () => void
  },
): Promise<ImportJob> {
  const form = new FormData()
  form.append('file', file)
  form.append('consent', opts.consent ? 'true' : 'false')
  form.append('config_version', opts.configVersion)
  if (opts.allowDuplicate) form.append('allow_duplicate', 'true')
  try {
    const res = await apiClient.post<ApiItem<ImportJob>>(
      '/imports/extract',
      form,
      {
        params: { account_id: accountID },
        headers: { 'Content-Type': 'multipart/form-data' },
        onUploadProgress: ({ loaded, total }) => { if (total && loaded >= total) opts.onUploaded?.() },
      },
    )
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

export async function getImportJob(jobID: number): Promise<ImportJob> {
  try {
    const res = await apiClient.get<ApiItem<ImportJob>>(`/imports/${jobID}`)
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

export async function discardImportJob(jobID: number): Promise<ImportJob> {
  try {
    const res = await apiClient.post<ApiItem<ImportJob>>(`/imports/${jobID}/discard`)
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

// commitImportJob applies the rows staged by a prior extractStatement call.
// No second egress — the staged rows are re-validated and inserted server-side.
// Per-row category choices travel separately from the review object.
export async function commitImportJob(
  jobID: number,
  review?: ImportReview,
  rowCategories?: ImportRowCategories,
): Promise<ImportResult> {
  try {
    const body = rowCategories && Object.keys(rowCategories).length
      ? { ...(review ?? {}), row_categories: rowCategories }
      : review
    const res = await apiClient.post<ApiItem<ImportResult>>(
      `/imports/${jobID}/commit`, body,
    )
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

// importTransactions uploads a CSV statement into an account. commit=false
// (default) previews — the backend classifies rows and writes nothing; pass
// commit=true to insert the new rows. Optional mapping overrides the
// auto-detected column→field assignment.
export async function importTransactions(
  accountID: number,
  file: File,
  opts: {
    review?: ImportReview
    commit?: boolean
    mapping?: Partial<ColumnMapping>
    rowCategories?: ImportRowCategories
    // aiMapping is set only on the first preview click, which is the owner's
    // consent to send headings and redacted rows to the AI target if local
    // column detection fails. Commits and re-previews never set it or
    // aiActivity.
    aiMapping?: boolean
    // aiActivity expands the same Preview consent to explaining uncertain
    // transaction activities from the redacted lines of the whole file. It goes
    // alone if the owner chose the columns that stopped that preview. Old
    // clients omit it, keeping their scope of a few rows.
    aiActivity?: boolean
    configVersion?: string
  } = {},
): Promise<ImportResult> {
  const form = new FormData()
  form.append('file', file)
  form.append('commit', opts.commit ? 'true' : 'false')
  if (opts.review) form.append('review', JSON.stringify(opts.review))
  if (opts.rowCategories && Object.keys(opts.rowCategories).length) {
    form.append('row_categories', JSON.stringify(opts.rowCategories))
  }
  if (opts.mapping?.date) form.append('date_col', opts.mapping.date)
  if (opts.mapping?.amount) form.append('amount_col', opts.mapping.amount)
  if (opts.mapping?.description) form.append('description_col', opts.mapping.description)
  if (opts.mapping?.debit) form.append('debit_col', opts.mapping.debit)
  if (opts.mapping?.credit) form.append('credit_col', opts.mapping.credit)
  if (opts.mapping?.balance) form.append('balance_col', opts.mapping.balance)
  if (opts.mapping?.date_format) form.append('date_format', opts.mapping.date_format)
  if (opts.mapping?.activity) form.append('activity_col', opts.mapping.activity)
  if (opts.mapping?.symbol) form.append('symbol_col', opts.mapping.symbol)
  if (opts.mapping?.quantity) form.append('quantity_col', opts.mapping.quantity)
  if (opts.mapping?.currency) form.append('currency_col', opts.mapping.currency)
  if (opts.mapping?.currency_code) form.append('currency_code', opts.mapping.currency_code)
  if (opts.mapping?.flip_sign) form.append('flip_sign', 'true')
  if (opts.aiMapping) form.append('ai_mapping', 'true')
  if (opts.aiActivity) form.append('ai_activity', 'true')
  if (opts.aiMapping || opts.aiActivity) {
    form.append('consent', 'true')
    if (opts.configVersion) form.append('config_version', opts.configVersion)
  }

  try {
    const res = await apiClient.post<ApiItem<ImportResult>>(
      '/imports',
      form,
      // Let the browser set the multipart boundary; override the client's
      // default application/json.
      { params: { account_id: accountID }, headers: { 'Content-Type': 'multipart/form-data' } },
    )
    return res.data.data
  } catch (err) {
    const body = (err as {
      response?: {
        data?: {
          code?: string
          headers?: string[]
          missing?: string[]
          samples?: SampleRow[]
          mapping?: Partial<ColumnMapping>
          ai_status?: string
          error?: string
        }
      }
    })?.response?.data
    if (body?.code === 'IMPORT_UNMAPPABLE') {
      throw new ImportUnmappableError(
        body.error ?? 'Could not detect columns',
        body.headers ?? [],
        body.missing ?? [],
        body.samples ?? [],
        body.mapping,
        body.ai_status,
      )
    }
    throw err
  }
}
