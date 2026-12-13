import { useEffect, useState } from 'react'
import { getPlaidSource, listPlaidSources } from '../api/plaidSources'
import type { PlaidSource, PlaidSourceDetail } from '../types/plaidSource'
import { AmountDisplay } from './AmountDisplay'
import { Pagination } from './Pagination'
import { DateDisplay } from './DateDisplay'
import { PlaidReplayPreview } from './PlaidReplayPreview'

const PAGE_SIZE = 25

const OUTCOMES: Record<string, string> = {
  booked: 'Booked',
  pending_review: 'Waiting for connection review',
  ignored: 'Ignored',
  failed: 'Could not book',
  skipped: 'Skipped',
  removed: 'Removed by Plaid',
  cancelled: 'Cancelled by Plaid',
}

const EVENTS: Record<PlaidSource['event'], string> = {
  added: 'New transaction',
  modified: 'Correction',
  removed: 'Removal',
  investment: 'Investment activity',
}

const REASONS: Record<string, string> = {
  history_capture: 'Retrieved later for an existing ledger entry.',
  account_retired: 'This is an older link for this account.',
  account_or_history_review: 'The account or its history still needs review.',
  account_not_in_import: 'This account was outside the selected import.',
  currency_not_account_quote: 'The source currency differs from the account currency.',
  date_outside_history: 'The source date is outside the import window.',
  existing_ledger_entry: 'A matching entry already exists.',
  linked_ledger_entry_deleted: 'The matching ledger entry was already deleted.',
  missing_amount: 'Plaid did not supply an amount.',
  missing_trade_quantity: 'Plaid did not supply a nonzero trade quantity.',
  missing_transfer_quantity: 'Plaid did not supply a nonzero transfer quantity.',
  missing_provider_id: 'Plaid did not supply a transaction ID.',
  missing_cancellation_target: 'Plaid did not identify the transaction it cancelled.',
  no_ledger_effect: 'This event does not create a ledger entry.',
  no_live_ledger_entry: 'No active ledger entry matched this removal.',
  provider_cancelled_entry: 'A separate Plaid event cancelled this transaction.',
  unresolved_security: 'Offbook could not match the security to an asset.',
  unverified_security_transfer: 'The source does not confirm a fee-free transfer of this asset.',
  unverified_revision_order: 'The older archive cannot confirm which correction was applied. The booked entry is kept.',
  pending_replaced_by_posted: 'The posted transaction replaced this authorization.',
  invalid_source_payload: 'The saved record could not be read.',
  invalid_source_security: 'The saved security could not be read.',
  missing_source_payload: 'The original record is unavailable.',
  removed: 'Plaid removed this transaction.',
  cancelled: 'Plaid cancelled this transaction.',
  mapping_failed: 'Offbook could not create a ledger entry from the supplied fields.',
}

type Load<T> = { kind: 'loading' } | { kind: 'error' } | { kind: 'ready'; data: T }

export function PlaidSourceList({ accountID, transactionID }: { accountID: number; transactionID?: number }) {
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [unbooked, setUnbooked] = useState(false)
  const [page, setPage] = useState(0)
  const [attempt, setAttempt] = useState(0)
  const [list, setList] = useState<Load<{ data: PlaidSource[]; total: number; page: number }>>({ kind: 'loading' })
  const [selected, setSelected] = useState<number>()
  const [showPreview, setShowPreview] = useState(false)
  const invalidDates = from !== '' && to !== '' && from > to

  useEffect(() => {
    if (invalidDates) return
    const controller = new AbortController()
    void listPlaidSources(accountID, {
      transaction_id: transactionID, from: from || undefined, to: to || undefined,
      unbooked, limit: PAGE_SIZE, offset: page * PAGE_SIZE,
    }, controller.signal).then(
      (data) => {
        if (controller.signal.aborted) return
        const last = Math.max(0, Math.ceil(data.total / PAGE_SIZE) - 1)
        if (page > last) setPage(last)
        else setList({ kind: 'ready', data: { ...data, page } })
      },
      () => {
        if (!controller.signal.aborted) setList({ kind: 'error' })
      },
    )
    return () => controller.abort()
  }, [accountID, transactionID, from, to, unbooked, page, attempt, invalidDates])

  const resetView = () => {
    setSelected(undefined)
    setShowPreview(false)
    setPage(0)
    setList({ kind: 'loading' })
  }

  const changingPage = list.kind === 'ready' && list.data.page !== page
  const showPage = (next: number) => {
    setSelected(undefined)
    setPage(next)
  }

  return (
    <div className="space-y-3 text-sm">
      {transactionID === undefined && (
        <div className="flex flex-wrap items-end gap-3">
          <label className="grid gap-1">From
            <input type="date" value={from} onChange={(e) => { setFrom(e.target.value); resetView() }} className="min-h-10 rounded border border-gray-300 px-2" />
          </label>
          <label className="grid gap-1">To
            <input type="date" value={to} onChange={(e) => { setTo(e.target.value); resetView() }} className="min-h-10 rounded border border-gray-300 px-2" />
          </label>
          <label className="inline-flex min-h-10 items-center gap-2">
            <input type="checkbox" checked={unbooked} onChange={(e) => { setUnbooked(e.target.checked); resetView() }} />
            Only unbooked
          </label>
          <button type="button" onClick={() => setShowPreview(true)} disabled={!from || !to || invalidDates || showPreview}
            className="min-h-10 rounded border border-indigo-700 px-3 text-indigo-700 disabled:opacity-40">Preview backfill</button>
        </div>
      )}
      {showPreview && <PlaidReplayPreview accountID={accountID} from={from} to={to} onClose={() => setShowPreview(false)}
        reasonLabel={(reason) => REASONS[reason] ?? reason.replaceAll('_', ' ')} />}
      {invalidDates ? <p role="alert">The end date must be on or after the start date.</p> : (
        <>
          {list.kind === 'loading' && <p role="status">Loading Plaid sources…</p>}
          {list.kind === 'error' && (
            <p role="alert">Could not load Plaid sources. <button type="button" className="underline" onClick={() => {
              setList({ kind: 'loading' })
              setAttempt((value) => value + 1)
            }}>Try again</button></p>
          )}
          {list.kind === 'ready' && list.data.data.length === 0 && (
            <p className="text-gray-600">{from || to || unbooked
              ? 'No saved Plaid records match these filters.'
              : 'No Plaid source has been saved here yet. Records appear as Plaid returns them during normal sync.'}</p>
          )}
          {list.kind === 'ready' && list.data.data.length > 0 && (
            <ul inert={changingPage} className="divide-y divide-gray-200 rounded border border-gray-200 inert:opacity-50">
              {list.data.data.map((row) => (
                <li key={row.id} className="p-3">
                  <button type="button" aria-expanded={selected === row.id} onClick={() => setSelected(selected === row.id ? undefined : row.id)}
                    className="w-full text-left font-medium text-indigo-700 hover:underline">
                    {row.booked_date && <><DateDisplay value={row.booked_date} /> · </>}{OUTCOMES[row.outcome] ?? row.outcome}
                    {' '}<span className="ml-2 font-normal text-gray-600">{EVENTS[row.event]}</span>
                  </button>
                  {row.reason && <p className="text-gray-600">{REASONS[row.reason] ?? row.reason.replaceAll('_', ' ')}</p>}
                  {selected === row.id && <PlaidSourceRecord accountID={accountID} sourceID={row.id} />}
                </li>
              ))}
            </ul>
          )}
          {list.kind === 'ready' && (
            <Pagination page={page} pages={Math.ceil(list.data.total / PAGE_SIZE)} onPage={showPage} loading={changingPage}
              range={changingPage ? 'Loading Plaid sources…' : `${page * PAGE_SIZE + 1}–${page * PAGE_SIZE + list.data.data.length} of ${list.data.total}`} />
          )}
        </>
      )}
    </div>
  )
}

function PlaidSourceRecord({ accountID, sourceID }: { accountID: number; sourceID: number }) {
  const [record, setRecord] = useState<Load<PlaidSourceDetail>>({ kind: 'loading' })
  useEffect(() => {
    const controller = new AbortController()
    void getPlaidSource(accountID, sourceID, controller.signal).then(
      (data) => { if (!controller.signal.aborted) setRecord({ kind: 'ready', data }) },
      () => { if (!controller.signal.aborted) setRecord({ kind: 'error' }) },
    )
    return () => controller.abort()
  }, [accountID, sourceID])

  if (record.kind === 'loading') return <p role="status">Loading the original record…</p>
  if (record.kind === 'error') return <p role="alert">Could not load the original record. Close it and try again.</p>
  const row = record.data
  return (
    <div className="mt-3 min-w-0 space-y-2">
      <p className="text-gray-600">First received <time dateTime={row.first_seen_at}>{new Date(row.first_seen_at).toLocaleString()}</time>.
        {row.last_seen_at !== row.first_seen_at && <> Last received <time dateTime={row.last_seen_at}>{new Date(row.last_seen_at).toLocaleString()}</time>.</>}
      </p>
      {row.supplemental_description && (
        <div>
          <p className="text-gray-600">Bank description received later on{' '}
            <time dateTime={row.supplemental_description.received_at}>{new Date(row.supplemental_description.received_at).toLocaleString()}</time>
          </p>
          <p className="whitespace-pre-wrap break-words">{row.supplemental_description.text}</p>
        </div>
      )}
      {row.entries.length > 0 && (
        <ul aria-label="Associated ledger entries">
          {row.entries.map((entry) => (
            <li key={entry.id}><DateDisplay value={entry.date} /> · <AmountDisplay amount={entry.amount} currency={entry.symbol} signed />{entry.deleted && ' · Deleted'}</li>
          ))}
        </ul>
      )}
      <pre aria-label="Original Plaid transaction" className="max-h-52 overflow-auto whitespace-pre-wrap break-all rounded bg-gray-100 p-2 text-xs">{row.payload}</pre>
      {row.security && <details>
        <summary className="cursor-pointer text-indigo-700">Original security</summary>
        <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-all rounded bg-gray-100 p-2 text-xs">{row.security}</pre>
      </details>}
    </div>
  )
}
