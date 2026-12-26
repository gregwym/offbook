import { ImportError } from '../../api/imports'
import type { GlobalAIUseCase } from '../../types/aiSettings'
import type { ImportJob } from '../../types/transaction'

export type ExtractionPhase = 'uploading' | 'reading' | 'checking'

export const PHASE_LABEL: Record<ExtractionPhase, string> = {
  uploading: 'Uploading', reading: 'Reading', checking: 'Checking',
}

export function jobPhase(job: ImportJob): ExtractionPhase {
  return job.phase === 'checking' ? 'checking' : 'reading'
}

// pagesRead says how far a long statement is, once the first part is read.
export function pagesRead(job: ImportJob | null): string | null {
  const { processed_pages: done, page_count: total } = job?.statement ?? {}
  return done && total && total > 1 ? `${done} of ${total} pages` : null
}

// An equity plan statement that Offbook recognized but could not read on its
// own. Nothing was sent; the owner decides whether AI reads it.
export const isUnreadLocally = (job: ImportJob | null) =>
  job?.status === 'failed' && !!job.error_code?.startsWith('equity_')

const isPdf = (file: File) => file.type === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf')

export const isPhoto = (file: File) => file.type.startsWith('image/') || /\.(png|jpe?g|gif|webp)$/i.test(file.name)

// fileMode picks the pipeline from the selected file: deterministic CSV or the
// AI document reader for a PDF or photo.
export function fileMode(file: File): 'csv' | 'ai' {
  return isPdf(file) || isPhoto(file) ? 'ai' : 'csv'
}

export function isNativePdfTarget(file: File, target: GlobalAIUseCase): boolean {
  if (!isPdf(file)) return false
  if (target.protocol === 'claude') return true
  return target.protocol === 'openai' && target.host === 'api.openai.com'
}

export function documentScopeSentence(file: File, target: GlobalAIUseCase): string {
  const host = target.host || 'the configured host'
  if (isNativePdfTarget(file, target)) {
    return `The entire original PDF will be sent to ${host}. It may contain names, addresses, account numbers, transactions and hidden metadata. Nothing is posted to your ledger yet.`
  }
  if (isPdf(file)) {
    return `All pages and readable text will be sent to ${host}. This may include names, addresses, account numbers and transactions. Nothing is posted to your ledger yet.`
  }
  return `The entire original photo will be sent to ${host}. It may contain names, addresses, account numbers and transactions. Nothing is posted to your ledger yet.`
}

export async function hashFileHex(file: File): Promise<string | null> {
  if (!globalThis.crypto?.subtle) return null
  try {
    const digest = await globalThis.crypto.subtle.digest('SHA-256', await file.arrayBuffer())
    return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('')
  } catch {
    return null
  }
}

// Failures recorded by earlier versions end with advice that reads as if the
// same file could not be read again.
const DISCOURAGES_RETRY = / (Choose the file again only if you intend a new request|Do not click Send again unless you intend to make a new request)\.$/

// jobFailureMessage says why a reading failed and what to do about it.
export function jobFailureMessage(job: ImportJob): string {
  const message = (job.error_message || 'The reading did not finish. Nothing was posted to your ledger.').replace(DISCOURAGES_RETRY, '')
  if (isUnreadLocally(job)) return `${message} You can have AI read it instead, or import a CSV export.`
  switch (job.error_code) {
    case 'unauthorized':
      return `${message} Ask an administrator to update the connection in Settings.`
    case 'not_configured':
      return 'Statement extraction is not configured. Ask an instance administrator to choose a connection in Settings.'
    default:
      return message
  }
}

const IMPORT_MESSAGES: Record<string, string> = {
  AI_IMPORT_UNAVAILABLE: 'Statement extraction is not configured. Ask an instance administrator, or choose a CSV file.',
  FILE_TOO_LARGE: 'This upload is over the 16 MiB whole-request limit. Nothing was sent to the AI service. Choose a smaller file or a CSV export.',
  IMPORT_EMPTY_EXTRACTION: 'No transactions could be read from this file. Try a clearer scan or a CSV export.',
  UNSUPPORTED_MEDIA_TYPE: 'The selected model does not support this file. Ask an administrator to choose a compatible connection or model; no other service was tried.',
  IMPORT_UNSUPPORTED_TYPE: 'The selected model does not support this file. Ask an administrator to choose a compatible connection or model; no other service was tried.',
}

export function importErrMsg(err: unknown): string {
  return (err instanceof ImportError && IMPORT_MESSAGES[err.code ?? '']) || errMsg(err)
}

// sendErrMsg also names a file that the browser can no longer read, because it
// was saved again or moved after it was chosen.
export async function sendErrMsg(err: unknown, file: File): Promise<string> {
  const readable = err instanceof ImportError || await file.slice(0, 1).arrayBuffer().then(() => true, () => false)
  return readable ? importErrMsg(err) : 'This file was changed or moved after you chose it. Choose it again.'
}

// undoErrMsg keeps a refused undo in plain language; the server's message for
// IMPORT_NOT_UNDOABLE chains internal reasons.
// The history refetches on that refusal, so the entry's blocked note names the
// newer import (#637).
export function undoErrMsg(err: unknown): string {
  if (isNotUndoable(err)) {
    return 'a newer import into this account has to be undone first.'
  }
  return errMsg(err)
}

export function isNotUndoable(err: unknown): boolean {
  const body = (err as { response?: { data?: { code?: string } } })?.response?.data
  return body?.code === 'IMPORT_NOT_UNDOABLE'
}

// csvErrMsg turns a whole-file CSV failure into plain language with a next
// step; the parser's own text ("file is empty", "read header: …") is not
// written for the user (#639).
export function csvErrMsg(err: unknown): string {
  const code = (err as { response?: { data?: { code?: string } } })?.response?.data?.code
  if (code === 'IMPORT_EMPTY') return 'This file has no transactions in it. Check you exported the right statement, then choose it again.'
  if (code === 'IMPORT_SEVERAL_ACCOUNTS') return 'This file has more than one list of holdings, usually one per account. Export one account at a time, then choose that file.'
  if (code === 'IMPORT_PARSE_ERROR') return 'This file couldn’t be read as a CSV. Export the statement from your bank as CSV, then choose it again.'
  return errMsg(err)
}

export function errMsg(err: unknown): string {
  const body = (err as { response?: { data?: { error?: string } } })?.response?.data
  if (body?.error) return body.error
  if (err instanceof Error) return err.message
  return 'Import failed.'
}

export const isUnread = (item: { error?: string; status?: string }) => item.status === 'error' || (item.status === undefined && !!item.error)
