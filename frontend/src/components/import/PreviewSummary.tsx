import { useMemo } from 'react'
import { AlertTriangle } from 'lucide-react'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryPicker, type PickerCategory } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'
import type { ImportResult, ImportRowCategories } from '../../types/transaction'
import { Pill, StatusTag } from './parts'
import { StatementHoldings } from './StatementHoldings'

export function PreviewSummary({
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
  // Keep every skipped row and every credit picker reachable, even past the
  // usual preview sample.
  const sample = rows.filter((row, index) =>
    index < 12 || row.status === 'error' || (row.status === 'new' && row.card_credit),
  )
  const issues = result.statement?.issues ?? []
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
        <p role="status" className="rounded-md border border-red-200 bg-surface px-3 py-2 text-sm text-red-800">
          {result.error_count === 1 ? '1 row can’t be read and will be skipped' : `${result.error_count} rows can’t be read and will be skipped`}
          {' '}(listed first below). To bring {result.error_count === 1 ? 'it' : 'them'} in, fix the file and import it
          again; rows already imported won’t be duplicated.
        </p>
      )}

      {(isAI || result.reconciled != null) && !issues.some((i) => i.code === 'unbalanced') && <ReconcileNote result={result} currency={currency} />}

      <StatementHoldings result={result} currency={currency} />

      <div className="overflow-hidden rounded-md border border-gray-200">
        <table className="w-full text-left text-sm">
          <thead className="bg-gray-50 text-xs uppercase text-gray-500">
            <tr>
              <th className="hidden px-3 py-1.5 font-medium sm:table-cell">Date</th>
              <th className="w-1/2 px-2 py-1.5 font-medium sm:px-3">Description and source</th>
              <th className="px-2 py-1.5 text-right font-medium sm:px-3">Amount</th>
              <th className="hidden whitespace-nowrap px-2 py-1.5 font-medium sm:table-cell sm:px-3">Page</th>
              <th className="whitespace-nowrap px-2 py-1.5 font-medium sm:px-3">Status</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-gray-100">
            {sample.map((row) => {
              const dateCell = row.status === 'error' ? <span className="text-gray-400">line {row.line}</span> : <DateDisplay value={row.date} />
              return (
                <tr
                  key={row.card_credit?.row_key ?? row.line}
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
                      // The picker takes the width the column has; it must not
                      // push Amount and Status out of view on a phone.
                      <div className="mt-1.5 space-y-1 rounded-md border border-indigo-100 contain-inline-size bg-indigo-50/60 px-2 py-1.5 text-xs text-indigo-950">
                        <p>{row.card_credit.detail}</p>
                        <CategoryPicker
                          label={`Category for ${row.description || 'card credit'} (line ${row.line})`}
                          value={String(rowCategories[row.card_credit.row_key] ?? row.card_credit.category_id ?? '')}
                          placeholder={row.card_credit.category_name ?? 'Choose a category…'}
                          categories={categories}
                          disabled={disabled}
                          onChange={(value) => onCardCategoryChange(row.card_credit!.row_key, value)}
                        />
                      </div>
                    )}
                  </td>
                  <td className="whitespace-nowrap px-2 py-1.5 text-right sm:px-3">
                    {row.status === 'error' ? '' : row.symbol ? <>{row.amount} {row.symbol}{row.cash && <><br />{row.cash} {currency}</>}</> : <AmountDisplay amount={row.amount} currency={row.currency ?? currency} signed />}
                  </td>
                  <td className="hidden whitespace-nowrap px-2 py-1.5 text-gray-600 sm:table-cell sm:px-3">
                    {row.page ? (
                      originalURL && result.source === 'pdf'
                        ? <a href={`${originalURL}#page=${row.page}`} target="_blank" rel="noreferrer" className="font-medium text-indigo-700 underline">p. {row.page}</a>
                        : <span>p. {row.page}</span>
                    ) : '—'}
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
        <p className="text-xs text-gray-500">Showing {sample.length} of {rows.length} rows.</p>
      )}
    </div>
  )
}

// ReconcileNote shows whether the extracted row sum matched a statement total —
// a cross-check on AI extraction (ADR-0019 §3).
function ReconcileNote({ result, currency }: { result: ImportResult; currency?: string }) {
  if (result.reconciled == null) {
    return (
      <p className="text-xs text-gray-500">
        No statement total was found to check the rows against.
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
      didn’t match the statement total{result.doc_totals && result.doc_totals.length > 0 ? ` (${result.doc_totals.join(', ')})` : ''}.
    </p>
  )
}
