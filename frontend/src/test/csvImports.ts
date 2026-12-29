import { http, HttpResponse } from 'msw'
import type { ColumnMapping, ImportReview, ImportRowCategories } from '../types/transaction'
import { server } from './server'

const API = '/api/v1'

// Step is one request for a CSV: a reading of the file, a preview with other
// choices, or the import.
export type Step = {
  step: 'read' | 'preview' | 'import'
  // A reading: whether AI may help, and the columns that the owner chose.
  consent?: boolean
  config_version?: string
  allow_duplicate?: boolean
  columns?: Partial<ColumnMapping>
  // A preview or the import: what the owner decided.
  review: ImportReview
  row_categories?: ImportRowCategories
}

type Answer =
  | { preview: Record<string, unknown> }
  // The owner has to choose the columns.
  | { columns: Record<string, unknown> }
  | { failed: { error_code: string; error_message: string } }

// csvImports answers for the import of a CSV as the server does: the file is
// uploaded once and stays there as job 60 while it is read again, previewed and
// imported. It returns the requests that it saw.
export function csvImports(answer: (step: Step) => Answer | Promise<Answer>): Step[] {
  const seen: Step[] = []
  const reading = async (step: Step) => {
    seen.push(step)
    const result = await answer(step)
    const failed = 'failed' in result
    return HttpResponse.json({
      data: {
        id: 60, status: failed ? 'failed' : 'extracted', phase: failed ? 'failed' : 'columns' in result ? 'columns' : 'preview',
        source: 'csv', file_name: 'bank.csv', dispatch_state: step.consent ? 'received' : 'not_sent', rows_total: 0,
        created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z',
        ...(failed ? result.failed : result),
      },
    }, { status: 202 })
  }
  server.use(
    http.post(`${API}/imports`, async ({ request }) => {
      const form = await request.formData()
      const version = form.get('config_version')
      return reading({
        step: 'read', consent: form.get('consent') === 'true', review: {},
        ...(version ? { config_version: String(version) } : {}),
        ...(form.get('allow_duplicate') === 'true' ? { allow_duplicate: true } : {}),
      })
    }),
    http.post(`${API}/imports/60/read`, async ({ request }) => {
      const body = await request.json() as Pick<Step, 'columns' | 'consent' | 'config_version'>
      return reading({ step: 'read', review: {}, ...body })
    }),
    http.post(`${API}/imports/60/commit`, async ({ request }) => {
      const { preview, row_categories, ...review } = await request.json() as ImportReview & Pick<Step, 'row_categories'>
      const step: Step = { step: preview ? 'preview' : 'import', review, ...(row_categories ? { row_categories } : {}) }
      seen.push(step)
      const result = await answer(step)
      return HttpResponse.json({ data: { ...('preview' in result ? result.preview : {}), committed: !preview } })
    }),
  )
  return seen
}
