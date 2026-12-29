import { apiClient, type ApiItem, type ApiList } from './client'
import type {
  ColumnMapping,
  ImportReview,
  ImportRowCategories,
  ImportHistoryEntry,
  ImportActivity,
  ImportJob,
  ImportResult,
} from '../types/transaction'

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

// Consent allows sending the file to the AI that the owner saw, which
// configVersion names. Without it only a CSV can be read.
export type ReadOptions = { consent: boolean; configVersion?: string }

// uploadImport has a CSV, a PDF or a photo read. The answer is a job that runs in
// the background until its preview is ready.
export async function uploadImport(
  accountID: number,
  file: File,
  opts: ReadOptions & {
    allowDuplicate?: boolean
    // The whole file has left this device; the server is reading it now.
    onUploaded?: () => void
  },
): Promise<ImportJob> {
  const form = new FormData()
  form.append('file', file)
  form.append('consent', opts.consent ? 'true' : 'false')
  if (opts.configVersion) form.append('config_version', opts.configVersion)
  if (opts.allowDuplicate) form.append('allow_duplicate', 'true')
  try {
    const res = await apiClient.post<ApiItem<ImportJob>>('/imports', form, {
      params: { account_id: accountID },
      // Let the browser set the multipart boundary; override the client's
      // default application/json.
      headers: { 'Content-Type': 'multipart/form-data' },
      onUploadProgress: ({ loaded, total }) => { if (total && loaded >= total) opts.onUploaded?.() },
    })
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

// readImport reads a CSV that waits for the owner once more: with the columns
// that they chose, with AI, or both. The server still has the file.
export async function readImport(jobID: number, opts: ReadOptions & { columns?: Partial<ColumnMapping> }): Promise<ImportJob> {
  try {
    const res = await apiClient.post<ApiItem<ImportJob>>(`/imports/${jobID}/read`, {
      columns: opts.columns, consent: opts.consent, config_version: opts.configVersion,
    })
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

// commitImportJob imports what the preview of a job shows, or previews it again
// with other choices. Nothing is sent to AI.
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
