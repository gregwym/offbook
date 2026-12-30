import { useMemo, useState } from 'react'
import { AlertTriangle } from 'lucide-react'
import { moneyText, quantityText } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryPicker, type PickerCategory } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'
import type { ImportResult, ImportRowCategories } from '../../types/transaction'
import { Fold } from '../ImportDecisions'
import { ListedNote, StatusTag } from './parts'
import { StatementHoldings } from './StatementHoldings'
import { LoanPreview } from '../loans/LoanPreview'
import { ACTIVITY_CHOICES } from './activityChoices'
import { inputClass } from '../fieldStyles'

export function PreviewSummary({
  result,
  currency,
  originalURL,
  categories,
  rowCategories,
  disabled,
  onCardCategoryChange,
  onActivityChange,
}: {
  result: ImportResult
  currency?: string
  originalURL?: string | null
  categories: PickerCategory[]
  rowCategories: ImportRowCategories
  disabled: boolean
  onCardCategoryChange: (rowKey: string, value: string) => void
  onActivityChange?: (line: number, activity: string) => void
}) {
  // Rows that need an activity first, then unreadable and low-confidence ones,
  // then new before duplicates, so the user sees what is skipped, what to review
  // and what a re-import adds (ADR-0019 §4). New rows whose word nobody could
  // read lead the new ones. Every skipped row stays listed whatever its line, or
  // the user can't find it to fix the file (#639).
  const rows = useMemo(() => {
    const rank = (r: ImportResult['rows'][number]) =>
      r.needs_activity ? 4 : r.status === 'error' ? 3 : r.needs_review ? 2 : r.status === 'new' ? (r.stated_activity ? 1.5 : 1) : 0
    return [...result.rows].sort((a, b) => rank(b) - rank(a))
  }, [result.rows])
  // Rows whose activity the owner opened or chose here. They keep their field.
  const [editing, setEditing] = useState<number[]>([])
  const [all, setAll] = useState(false)
  // Keep every row that is skipped or asks for something reachable, even past
  // the usual preview sample.
  const sample = rows.filter((row, index) =>
    all || index < 12 || row.status === 'error' || (row.status === 'new' && row.card_credit) || editing.includes(row.line),
  )
  const paged = rows.some((row) => row.page)
  const issues = result.statement?.issues ?? []
  const isAI = result.source === 'pdf' || result.source === 'photo'
  const needsActivity = rows.filter((row) => row.needs_activity).length
  const skipped = result.error_count - needsActivity

  return (
    <div className="space-y-3">
      {needsActivity > 0 && (
        <p role="status" className="rounded-lg border border-warn/30 bg-surface px-3 py-2 text-sm text-warn">
          {needsActivity === 1 ? '1 row needs an activity chosen below' : `${needsActivity} rows need an activity chosen below`}
          {' '}before it can be imported. The original date, amount and units stay as printed; nothing is skipped silently.
        </p>
      )}
      {skipped > 0 && (
        <p role="status" className="rounded-lg border border-loss/30 bg-surface px-3 py-2 text-sm text-loss">
          {skipped === 1 ? '1 row can’t be read and will be skipped' : `${skipped} rows can’t be read and will be skipped`}
          {' '}(listed first below). To bring {skipped === 1 ? 'it' : 'them'} in, fix the file and import it
          again; rows already imported won’t be duplicated.
        </p>
      )}

      {(isAI || result.reconciled != null) && !issues.some((i) => i.code === 'unbalanced') && <ReconcileNote result={result} currency={currency} />}

      <StatementHoldings result={result} currency={currency} />

      {result.loan && <LoanPreview loan={result.loan} currency={currency} />}

      {/* Nothing here clips, so a list opened from the last row stays whole. */}
      {rows.length > 0 && <div className="border-b border-line">
        <table className="w-full text-left text-sm">
          <thead className="table-head">
            <tr>
              <th className="hidden px-3 py-1.5 font-medium sm:table-cell">Date</th>
              <th className="px-2 py-1.5 font-medium sm:w-1/2 sm:px-3">Description and source</th>
              <th className="px-2 py-1.5 text-right font-medium sm:px-3">Amount</th>
              {paged && <th className="hidden whitespace-nowrap px-2 py-1.5 font-medium sm:table-cell sm:px-3">Page</th>}
              <th className="whitespace-nowrap px-2 py-1.5 font-medium sm:px-3">Status</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {sample.map((row) => {
              const unreadable = row.status === 'error' && !row.needs_activity
              const hasDate = !!row.date && !row.date.startsWith('0001-')
              const dateCell = unreadable || !hasDate ? <span className="text-soft">line {row.line}</span> : <DateDisplay value={row.date} />
              const editable = !isAI && (row.needs_activity || editing.includes(row.line))
              // Every row that says what it is shows it, whoever read it. A
              // word that is none of the activities stays as the file has it.
              const known = ACTIVITY_CHOICES.find((choice) => choice.value === row.activity)
              const activity = !editable && row.status !== 'error' && (known?.label ?? (row.stated_activity && `“${row.stated_activity}” in the file`))
              const readByAI = !isAI && row.activity_from_ai
              const activityValue = row.needs_activity ? '' : known?.value ?? ''
              const hasOriginal = row.needs_activity && row.original_amount != null
              return (
                <tr
                  key={row.card_credit?.row_key ?? row.line}
                  className={
                    row.status === 'error'
                      ? row.needs_activity ? 'bg-warn-wash/40' : 'bg-loss-wash/40'
                      : row.needs_review
                        ? 'bg-warn-wash/50'
                        : undefined
                  }
                >
                  <td className="hidden whitespace-nowrap px-3 py-1.5 text-body sm:table-cell">
                    {dateCell}
                  </td>
                  <td className="px-2 py-1.5 text-body [overflow-wrap:anywhere] sm:px-3">
                    {/* Phones drop the Date column so Status stays in view (#554). */}
                    <div className="text-xs text-sub sm:hidden">{dateCell}</div>
                    <div>
                      {row.status === 'error'
                        ? row.needs_activity
                          ? (
                            <div className="space-y-0.5">
                              <div className="text-body">{row.description || <span className="text-soft">—</span>}</div>
                              <div className="text-warn">Line {row.line}: choose the activity for this row before importing.</div>
                              {row.error && <div className="text-xs text-sub">{row.error}.</div>}
                            </div>
                          )
                          : <span className="text-loss">{row.error}</span>
                        : row.description || <span className="text-soft">—</span>}
                    </div>
                    {activity && (
                      <div className="mt-0.5 text-xs text-sub">
                        {activity}{readByAI && ' · read by AI'}
                        {!isAI && <>{' · '}<button type="button" className="link" disabled={disabled} aria-label={`Change activity for line ${row.line}`} onClick={() => setEditing([...editing, row.line])}>Change</button></>}
                      </div>
                    )}
                    <ListedNote row={row} className="mt-0.5" />
                    {editable && (
                      <div className="mt-1.5 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                        <label htmlFor={`row-activity-${row.line}`} className="text-xs text-sub">Activity</label>
                        <select
                          id={`row-activity-${row.line}`}
                          aria-label={`Activity for line ${row.line}`}
                          className={`${inputClass} w-auto min-w-[8rem] max-w-full`}
                          disabled={disabled}
                          value={activityValue}
                          onChange={(e) => {
                            if (!e.target.value) return
                            setEditing([...editing.filter((line) => line !== row.line), row.line])
                            onActivityChange?.(row.line, e.target.value)
                          }}
                        >
                          <option value="">Choose…</option>
                          {ACTIVITY_CHOICES.map((choice) => (
                            <option key={choice.value} value={choice.value}>{choice.label}</option>
                          ))}
                        </select>
                      </div>
                    )}
                    {row.posted_date && <div className="mt-0.5 text-xs text-sub">Posted <DateDisplay value={row.posted_date} /></div>}
                    {row.memo_lines && row.memo_lines.length > 0 && (
                      <div className="mt-0.5 text-xs text-sub">{row.memo_lines.join(' · ')}</div>
                    )}
                    {(row.source_text || row.source_locator) && (
                      <div className="mt-1 border-l-2 border-line pl-2 text-xs text-sub">
                        {row.source_text && <span>“{row.source_text}”</span>}
                        {row.source_locator && <span className="ml-1 font-mono">[{row.source_locator}]</span>}
                      </div>
                    )}
                    {row.status === 'new' && row.card_credit && (
                      // The picker takes the width the column has; it must not
                      // push Amount and Status out of view on a phone.
                      <div className="note note-info mt-1.5 space-y-1 contain-inline-size">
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
                    {unreadable
                      ? ''
                      : row.symbol
                        ? <>
                          <AmountDisplay amount={row.amount} currency={row.symbol} exact />
                          {row.cash && <><br /><AmountDisplay amount={row.cash} currency={currency} exact /></>}
                          {hasOriginal && <><br /><AmountDisplay amount={row.original_amount} currency={currency} exact /></>}
                        </>
                        : <AmountDisplay amount={hasOriginal ? row.original_amount! : row.amount} currency={row.currency ?? currency} exact inflow={!(row.needs_activity && result.mapping.unsigned)} />}
                  </td>
                  {paged && <td className="hidden whitespace-nowrap px-2 py-1.5 text-sub sm:table-cell sm:px-3">
                    {row.page ? (
                      originalURL && result.source === 'pdf'
                        ? <a href={`${originalURL}#page=${row.page}`} target="_blank" rel="noreferrer" className="link">p. {row.page}</a>
                        : <span>p. {row.page}</span>
                    ) : '—'}
                  </td>}
                  <td className="px-2 py-1.5 sm:px-3">
                    <div className="flex items-center gap-1.5">
                      <StatusTag status={row.needs_activity ? 'review' : row.status} />
                      {row.needs_review && row.status !== 'error' && (
                        <span title={`low confidence: ${(row.confidence * 100).toFixed(0)}%`} className="text-warn">
                          <AlertTriangle size={13} />
                        </span>
                      )}
                    </div>
                    {row.needs_review && row.status !== 'error' && (
                      <p className="mt-0.5 text-xs text-warn">Check against page {row.page ?? 'source'}: lower confidence ({(row.confidence * 100).toFixed(0)}%).</p>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>}
      {rows.length > sample.length && (
        <p className="text-xs text-sub">Showing {sample.length} of {rows.length} rows. <button type="button" className="link" onClick={() => setAll(true)}>Show all</button></p>
      )}
      {result.notes && result.notes.length > 0 && (
        <Fold title={result.notes.length === 1 ? '1 line is a note, not a transaction' : `${result.notes.length} lines are notes, not transactions`}>
          <ul className="space-y-1 py-2.5 text-xs">
            {result.notes.map((note) => <li key={note.line} className="wrap-anywhere"><span className="text-soft">Line {note.line}</span> {note.text}</li>)}
          </ul>
        </Fold>
      )}
    </div>
  )
}

// ReconcileNote shows whether the extracted row sum matched a statement total —
// a cross-check on AI extraction (ADR-0019 §3).
function ReconcileNote({ result, currency }: { result: ImportResult; currency?: string }) {
  if (result.loan) {
    // A loan statement checks payments against printed period totals and the
    // principal rows against printed principal or the balance change (#1258);
    // its principal rows are never compared with whole payment amounts.
    if (result.reconciled === true && result.totals_prove_rows === true) {
      return <p className="text-xs text-gain">✓ Principal total matches the statement’s principal paid this period.</p>
    }
    if (result.reconciled == null) {
      return <p className="text-xs text-sub">No statement total was found to check the rows against.</p>
    }
    if (result.reconciled === true) {
      return <p className="text-xs text-sub">The statement doesn’t print a total that proves every row.</p>
    }
    return null
  }
  const checks = (result.checks ?? []).filter((c) => c.rows > 0)
  if (checks.length > 0) {
    const matched = checks.filter((c) => c.state === 'matched')
    const unchecked = checks.filter((c) => c.state === 'unchecked')
    const amountText = (amount = '0', asset: string) => asset ? quantityText(amount) : moneyText(amount, currency)
    return (
      <div className="space-y-1 break-words text-xs">
        {matched.length > 0 && <p className="text-gain">
          ✓ The opening plus every change equals the closing: {matched.map((c) => `${c.asset || 'Cash'} ${amountText(c.opening, c.asset)} → ${amountText(c.closing, c.asset)}`).join(', ')}.
        </p>}
        {unchecked.length > 0 && <p className="text-sub">
          Can’t be checked, because the statement doesn’t print both an opening and a closing: {unchecked.map((c) => c.asset || 'cash').join(', ')}.
        </p>}
      </div>
    )
  }
  if (result.reconciled == null) {
    return (
      <p className="text-xs text-sub">
        No statement total was found to check the rows against.
      </p>
    )
  }
  if (result.reconciled) {
    return (
      <p className="text-xs text-gain">
        ✓ Row total{result.row_sum ? ' ' : ''}
        {result.row_sum && <AmountDisplay amount={result.row_sum} currency={currency} inflow />} matches the statement
        total.
      </p>
    )
  }
  return (
    <p className="flex items-center gap-1.5 text-xs text-warn">
      <AlertTriangle size={13} /> Row total
      {result.row_sum && <> <AmountDisplay amount={result.row_sum} currency={currency} inflow /> </>}
      didn’t match the statement total{result.doc_totals && result.doc_totals.length > 0 ? ` (${result.doc_totals.join(', ')})` : ''}.
    </p>
  )
}
