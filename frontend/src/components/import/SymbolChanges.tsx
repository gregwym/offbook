import type { ImportResult, ImportReview, SymbolRename } from '../../types/transaction'
import { quantityText } from '../../lib/money'
import { inputClass } from '../fieldStyles'

type Props = {
  result: ImportResult
  review: ImportReview
  busy: boolean
  revise: (review: ImportReview) => void
}

const without = (symbols: Record<string, string> = {}, symbol: string) =>
  Object.fromEntries(Object.entries(symbols).filter(([key]) => key !== symbol))

const other = (pair: SymbolRename, symbol: string) => (pair.symbol === symbol ? pair.to : pair.symbol)

// SymbolChanges is about the symbols of a CSV. It shows which of them are one
// security, and asks about each one that the file sells below zero. A symbol
// that stands for itself in review.symbols is a security of its own.
export function SymbolChanges({ result, review, busy, revise }: Props) {
  const renames = result.renames ?? []
  const oversold = result.oversold ?? []
  if (!renames.length && !oversold.length) return null
  const stand = (symbol: string, to: string) => revise({ ...review, symbols: { ...review.symbols, [symbol]: to } })
  return <>
    {oversold.length > 0 && (
      <section aria-label="Below zero" className={`space-y-2 rounded-lg border p-3 text-sm text-body ${oversold.every((o) => o.settled) ? 'border-line' : 'border-warn/30 bg-warn-wash'}`}>
        <h3 className="font-medium text-ink">More sold than the account has</h3>
        {oversold.map((o) => (
          <div key={o.symbol} className="space-y-1">
            <label htmlFor={`oversold-${o.symbol}`} className="block wrap-anywhere">
              After this import, <strong className="text-ink">{o.symbol}</strong> is at {quantityText(o.after)}. Did the security change its symbol?
            </label>
            <select id={`oversold-${o.symbol}`} aria-label={`Why ${o.symbol} is below zero`} className={inputClass} disabled={busy}
              value={o.settled ? o.symbol : ''}
              onChange={(e) => {
                const same = o.same?.find((s) => other(s, o.symbol) === e.target.value)
                if (same) stand(same.symbol, same.to)
                else if (e.target.value) stand(o.symbol, o.symbol)
                else revise({ ...review, symbols: without(review.symbols, o.symbol) })
              }}>
              <option value="">Not sure yet</option>
              {o.same?.map((s) => {
                const symbol = other(s, o.symbol)
                return <option key={symbol} value={symbol}>Yes, it is the same security as {symbol}</option>
              })}
              <option value={o.symbol}>No, and below zero is right</option>
            </select>
          </div>
        ))}
        {oversold.some((o) => !o.settled) && <p className="text-xs">If neither fits, an earlier purchase is missing from your ledger. You can import without an answer; the amounts are saved as the file has them.</p>}
      </section>
    )}
    {renames.length > 0 && (
      <section aria-label="Renamed securities" className="space-y-2 rounded-lg border border-line p-3 text-sm text-body">
        <h3 className="font-medium text-ink">Renamed securities</h3>
        <ul className="space-y-1.5">
          {renames.map((r) => {
            const together = r.merged
            return (
              <li key={r.symbol} className="wrap-anywhere">
                {r.old && r.now
                  ? <><strong className="text-ink">{r.old}</strong> {together ? 'is now' : 'may now be'} <strong className="text-ink">{r.now}</strong></>
                  : <><strong className="text-ink">{r.symbol}</strong> is the same security as <strong className="text-ink">{r.to}</strong></>}
                {r.from_ai && ' · read by AI'}
                {' · '}{together ? `saved as ${r.to}` : 'saved as two securities'}
                {' · '}
                <button type="button" className="link" disabled={busy} aria-label={together ? `Keep ${r.symbol} and ${r.to} apart` : `${r.symbol} and ${r.to} are one security`}
                  onClick={() => stand(r.symbol, together ? r.symbol : r.to)}>
                  {together ? 'Keep apart' : 'They are one'}
                </button>
              </li>
            )
          })}
        </ul>
      </section>
    )}
  </>
}
