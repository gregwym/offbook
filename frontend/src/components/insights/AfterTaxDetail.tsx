import { useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { listTransactions } from '../../api/transactions'
import { updateUserSettings } from '../../api/userSettings'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { errMsg } from '../../lib/errors'
import type { AfterTaxHolding, AfterTaxUnknown } from '../../types/dashboard'
import type { Transaction } from '../../types/transaction'
import type { UpdateUserSettingsInput } from '../../types/userSettings'
import { AmountDisplay } from '../AmountDisplay'
import { EditDetailsModal } from '../EditDetailsModal'
import { PartialBadge } from '../PartialBadge'
import { DetailSheet } from './DetailSheet'
import { type PeriodView, whileLoading } from './view'

type Props = {
  data: InsightsData
  view: PeriodView
  onClose: () => void
  onSaved: () => void
}

function termLabel(term: string | undefined): string {
  switch (term) {
    case 'long': return 'Long-term'
    case 'short': return 'Short-term'
    case 'mixed': return 'Long & short-term'
    default: return ''
  }
}

// AfterTaxDetail explains the estimate on the Net worth card and is the only
// place the two tax rates are edited (#1261).
export function AfterTaxDetail({ data, view, onClose, onSaved }: Props) {
  const at = data.after_tax
  const currency = at?.currency ?? data.net_worth_currency ?? 'USD'
  const [longRate, setLongRate] = useState(at?.long_term_rate ?? '')
  const [shortRate, setShortRate] = useState(at?.short_term_rate ?? '')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [editing, setEditing] = useState<{ tx: Transaction; symbol: string } | null>(null)
  const [expanded, setExpanded] = useState<string | null>(null)
  const [opening, setOpening] = useState(false)

  if (!at) return null

  const parseRate = (text: string): string | null => {
    const trimmed = text.trim()
    if (trimmed === '') return ''
    if (!/^\d+(\.\d+)?$/.test(trimmed)) return null
    const n = Number(trimmed)
    if (!(n >= 0 && n <= 100)) return null
    return trimmed
  }

  const saveRates = async () => {
    const nextLong = parseRate(longRate)
    const nextShort = parseRate(shortRate)
    if (nextLong == null || nextShort == null) {
      setError('Tax rates must be numbers between 0 and 100.')
      return
    }
    const patch: UpdateUserSettingsInput = {}
    if (nextLong === '') {
      if (at.long_term_rate != null) patch.clear_long_term_tax_rate = true
    } else if (nextLong !== (at.long_term_rate ?? '')) {
      patch.long_term_tax_rate = nextLong
    }
    if (nextShort === '') {
      if (at.short_term_rate != null) patch.clear_short_term_tax_rate = true
    } else if (nextShort !== (at.short_term_rate ?? '')) {
      patch.short_term_tax_rate = nextShort
    }
    if (Object.keys(patch).length === 0) return
    setSaving(true)
    setError(null)
    try {
      await updateUserSettings(patch)
      onSaved()
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  const openFill = async (id: number, symbol: string) => {
    setOpening(true)
    setError(null)
    try {
      const found = await listTransactions({ transaction_id: id, limit: 1 })
      const tx = found.items[0]
      if (!tx) throw new Error('That entry could not be read.')
      setEditing({ tx, symbol })
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setOpening(false)
    }
  }

  const pickUnknown = (u: AfterTaxUnknown) => {
    const key = `${u.account_id}-${u.asset_id}`
    if (u.rows.length === 1) {
      void openFill(u.rows[0].id, u.symbol)
    } else if (u.rows.length > 1) {
      setExpanded((current) => (current === key ? null : key))
    }
  }

  return (
    <>
      <DetailSheet title="After tax" sub={<span className="text-xs text-sub">Estimate, as if you sold everything today.</span>} onClose={onClose} size="lg">
        <div className={`sheet-body space-y-5 ${whileLoading(view)}`}>
          <dl className="space-y-2">
            <Line label="Net worth"><AmountDisplay amount={at.net_worth} currency={currency} /></Line>
            <Line label="Estimated tax">
              {at.needs_rates ? <span className="text-sub">Set tax rates</span> : <AmountDisplay amount={at.estimated_tax} currency={currency} />}
            </Line>
            <Line label="After tax">
              {at.needs_rates ? <span className="text-sub">Set tax rates</span> : (
                <span>
                  <AmountDisplay amount={at.after_tax} currency={currency} />
                  {!at.complete && <PartialBadge title="Some taxable holdings have no cost yet." />}
                </span>
              )}
            </Line>
          </dl>

          <section aria-label="Tax rates" className="space-y-2">
            <div className="grid gap-3 sm:grid-cols-2">
              <div>
                <label htmlFor="after-tax-long-rate" className="field-label">Long-term gains</label>
                <div className="mt-1 flex items-center gap-1.5">
                  <input id="after-tax-long-rate" inputMode="decimal" value={longRate} onChange={(e) => setLongRate(e.target.value)} placeholder="e.g. 20" className="input w-full" />
                  <span className="text-sub">%</span>
                </div>
                <p className="mt-1 text-xs text-sub">Combined federal and state rate on gains from holdings kept over a year.</p>
              </div>
              <div>
                <label htmlFor="after-tax-short-rate" className="field-label">Short-term gains and income</label>
                <div className="mt-1 flex items-center gap-1.5">
                  <input id="after-tax-short-rate" inputMode="decimal" value={shortRate} onChange={(e) => setShortRate(e.target.value)} placeholder="e.g. 35" className="input w-full" />
                  <span className="text-sub">%</span>
                </div>
                <p className="mt-1 text-xs text-sub">Combined federal and state rate on short-term gains and retirement withdrawals.</p>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <button type="button" onClick={() => void saveRates()} disabled={saving} className="btn btn-primary">
                {saving ? 'Saving…' : 'Save tax rates'}
              </button>
              {error && <div role="alert" className="note note-error">{error}</div>}
            </div>
          </section>

          <section aria-label="Gains" className="space-y-1.5 text-sm">
            <Line label="Long-term net gain"><AmountDisplay amount={at.long_term_gain} currency={currency} signed showPlus /></Line>
            <Line label="Short-term net gain"><AmountDisplay amount={at.short_term_gain} currency={currency} signed showPlus /></Line>
            <Line label="Unused loss"><AmountDisplay amount={at.unused_loss} currency={currency} /></Line>
          </section>

          {at.holdings.length > 0 && (
            <section aria-label="Holdings" className="space-y-2">
              <h3 className="text-sm font-semibold text-ink">Holdings</h3>
              <ul className="space-y-3">
                {at.holdings.map((h) => <HoldingRow key={`${h.account_id}-${h.asset_id}`} h={h} currency={currency} />)}
              </ul>
            </section>
          )}

          {at.unknown_cost.length > 0 && (
            <section aria-label="Cost unknown" className="space-y-2">
              <h3 className="text-sm font-semibold text-ink">Cost unknown</h3>
              <ul className="space-y-2">
                {at.unknown_cost.map((u) => {
                  const key = `${u.account_id}-${u.asset_id}`
                  const row = (
                    <>
                      <span className="min-w-0 flex-1 text-left">
                        <span className="block truncate font-medium text-ink">{u.symbol}</span>
                        <span className="block truncate text-xs text-sub">{u.account_name}</span>
                      </span>
                      <AmountDisplay amount={u.value} currency={currency} className="text-sm text-ink" />
                      {u.rows.length > 0 && <ChevronRight size={15} className="shrink-0 text-soft" aria-hidden="true" />}
                    </>
                  )
                  return (
                    <li key={key} className="border-t border-line first:border-t-0">
                      {u.rows.length > 0 ? (
                        <button type="button" onClick={() => pickUnknown(u)} disabled={opening} className="flex w-full items-center gap-2 py-2 text-left">
                          {row}
                        </button>
                      ) : (
                        <div className="flex items-center gap-2 py-2">{row}</div>
                      )}
                      {expanded === key && u.rows.length > 1 && (
                        <ul className="mb-2 space-y-1 pl-2">
                          {u.rows.map((r) => (
                            <li key={r.id}>
                              <button type="button" onClick={() => void openFill(r.id, u.symbol)} disabled={opening} className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs hover:bg-muted">
                                <span className="min-w-0 truncate"><span className="text-ink">{r.date}</span> {r.description}</span>
                                <AmountDisplay amount={r.amount} currency={u.symbol} exact className="shrink-0" />
                              </button>
                            </li>
                          ))}
                        </ul>
                      )}
                    </li>
                  )
                })}
              </ul>
            </section>
          )}

        </div>
      </DetailSheet>
      {editing && (
        <EditDetailsModal
          tx={editing.tx}
          currency={editing.symbol}
          suggestions={[]}
          showTotalCost
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            setExpanded(null)
            onSaved()
          }}
        />
      )}
    </>
  )
}

function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <dt className="text-sm text-sub">{label}</dt>
      <dd className="text-right font-semibold text-ink">{children}</dd>
    </div>
  )
}

function HoldingRow({ h, currency }: { h: AfterTaxHolding; currency: string }) {
  const term = termLabel(h.term)
  return (
    <li className="border-t border-line pt-2 first:border-t-0 first:pt-0">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="truncate text-sm font-medium text-ink">{h.symbol}</div>
          <div className="truncate text-xs text-sub">{h.account_name}{term ? ` · ${term}` : ''}</div>
        </div>
        <div className="shrink-0 text-right text-sm font-semibold text-ink">
          {h.gain != null ? <AmountDisplay amount={h.gain} currency={currency} signed showPlus /> : <span className="text-sub">—</span>}
        </div>
      </div>
      <dl className="mt-1 grid grid-cols-2 gap-x-3 gap-y-0.5 text-xs text-sub">
        <div className="flex min-w-0 justify-between gap-1"><dt>Value</dt><dd className="truncate text-ink"><AmountDisplay amount={h.value} currency={currency} /></dd></div>
        <div className="flex min-w-0 justify-between gap-1"><dt>Cost</dt><dd className="truncate text-ink">{h.cost != null ? <AmountDisplay amount={h.cost} currency={currency} /> : 'Unknown'}</dd></div>
      </dl>
    </li>
  )
}
