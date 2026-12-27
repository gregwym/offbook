import { useEffect, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { getSourceRecord, listSourceRecords } from '../api/sourceRecords'
import type { SourceRecord, SourceRecordDetail } from '../types/sourceRecord'
import { AmountDisplay } from './AmountDisplay'
import { Pagination } from './Pagination'
import { DateDisplay } from './DateDisplay'

const PAGE_SIZE = 25

const OUTCOMES: Record<string, string> = {
  booked: 'Booked',
  linked: 'Same as your entry',
  report: 'Balance',
  pending_review: 'Not booked yet',
  ignored: 'Ignored',
  failed: 'Could not book',
  skipped: 'Skipped',
  removed: 'Removed by the bank',
  cancelled: 'Cancelled by the bank',
}

const EVENTS: Record<string, string> = {
  modified: 'Correction',
  removed: 'Removal',
}

const REASONS: Record<string, string> = {
  account_retired: 'A newer connection updates this account.',
  other_connection: 'Another connection to this account had already booked it.',
  account_or_history_review: 'Offbook needs to know which account this belongs to.',
  account_not_in_import: 'This account was outside the selected import.',
  currency_not_account_quote: 'Its currency differs from the account currency.',
  date_outside_history: 'Its date is outside the import window.',
  linked_ledger_entry_deleted: 'The matching entry was already deleted.',
  missing_amount: 'The bank did not supply an amount.',
  missing_trade_quantity: 'The bank did not supply a nonzero trade quantity.',
  missing_transfer_quantity: 'The bank did not supply a nonzero transfer quantity.',
  missing_provider_id: 'The bank did not supply a transaction ID.',
  missing_cancellation_target: 'The bank did not say which transaction it cancelled.',
  no_ledger_effect: 'This does not change the account.',
  no_live_ledger_entry: 'No entry matched this removal.',
  other_evidence: 'Another source still supports the entry.',
  provider_cancelled_entry: 'The bank cancelled this transaction later.',
  unresolved_security: 'Offbook could not match the security to an asset.',
  unverified_security_transfer: 'The bank does not confirm a fee-free transfer of this asset.',
  replaced_pending: 'The posted transaction replaced this pending one.',
  cursor_already_advanced: 'Another sync had already imported this.',
  day_total: 'Together, the shares of that day match what another source reports.',
  repeated_line: 'Another line of the same file tells the same event.',
  duplicate_added: 'The bank sent this again.',
  possible_overlap: 'It may be an entry you already have. Decide on the Organize page.',
  conflict: 'It differs from what this source said before.',
  pending: 'The bank has not posted it yet.',
  invalid_date_or_provider_id: 'The bank did not supply a usable date or transaction ID.',
  removed: 'The bank removed this transaction.',
  cancelled: 'The bank cancelled this transaction.',
  mapping_failed: 'Offbook could not create an entry from the supplied fields.',
}

// An older version, or an import that was undone, no longer counts.
function labels(row: SourceRecord) {
  return [
    OUTCOMES[row.outcome] ?? row.outcome,
    row.event && EVENTS[row.event],
    row.outcome === 'booked' && !row.current && 'Older version',
  ].filter(Boolean).join(' · ')
}

type Load<T> = { kind: 'loading' } | { kind: 'error' } | { kind: 'ready'; data: T }

// SourceRecordList shows what the banks and files said: for an account with
// filters, or everything behind one entry. An entry the owner typed has
// nothing to show.
export function SourceRecordList({ accountID, transactionID }: { accountID: number; transactionID?: number }) {
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [unbooked, setUnbooked] = useState(false)
  const [page, setPage] = useState(0)
  const [attempt, setAttempt] = useState(0)
  const [list, setList] = useState<Load<{ data: SourceRecord[]; total: number; page: number }>>({ kind: 'loading' })
  const [selected, setSelected] = useState<number>()
  const invalidDates = from !== '' && to !== '' && from > to

  useEffect(() => {
    if (invalidDates) return
    const controller = new AbortController()
    void listSourceRecords(accountID, {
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
          <label className="field-label min-w-36 flex-1">From
            <input type="date" value={from} onChange={(e) => { setFrom(e.target.value); resetView() }} className="input mt-1 block w-full" />
          </label>
          <label className="field-label min-w-36 flex-1">To
            <input type="date" value={to} onChange={(e) => { setTo(e.target.value); resetView() }} className="input mt-1 block w-full" />
          </label>
          <label className="inline-flex min-h-10 items-center gap-2">
            <input type="checkbox" checked={unbooked} onChange={(e) => { setUnbooked(e.target.checked); resetView() }} />
            Only unbooked
          </label>
        </div>
      )}
      {invalidDates ? <p role="alert">The end date must be on or after the start date.</p> : (
        <>
          {list.kind === 'loading' && <p role="status">Loading sources…</p>}
          {list.kind === 'error' && (
            <p role="alert">Could not load the sources. <button type="button" className="underline" onClick={() => {
              setList({ kind: 'loading' })
              setAttempt((value) => value + 1)
            }}>Try again</button></p>
          )}
          {list.kind === 'ready' && list.data.data.length === 0 && (
            <p className="text-sub">{from || to || unbooked
              ? 'No sources match these filters.'
              : 'Nothing has been synced or imported here yet.'}</p>
          )}
          {list.kind === 'ready' && list.data.data.length > 0 && (
            <ul inert={changingPage} className="divide-y divide-line rounded-lg border border-line inert:opacity-50">
              {list.data.data.map((row) => (
                <li key={row.id}>
                  <button
                    type="button"
                    aria-expanded={selected === row.id}
                    onClick={() => setSelected(selected === row.id ? undefined : row.id)}
                    className="flex w-full items-start gap-3 px-3.5 py-3 text-left hover:bg-canvas"
                  >
                    <span className="min-w-0 flex-1 wrap-anywhere">
                      {row.description && <span className="block font-medium text-ink">{row.description}</span>}
                      <span className="block text-xs text-sub">
                        {row.booked_date && <><DateDisplay value={row.booked_date} /> · </>}{row.origin || row.source.toUpperCase()}
                      </span>
                      {row.reason && row.outcome !== 'booked' && <span className="mt-0.5 block text-xs text-sub">{REASONS[row.reason] ?? row.reason.replaceAll('_', ' ')}</span>}
                    </span>
                    <span className={`badge ${row.outcome === 'failed' || row.outcome === 'pending_review' ? 'badge-warn' : ''}`}>{labels(row)}</span>
                    <ChevronDown size={16} aria-hidden="true" className={`mt-0.5 shrink-0 text-sub ${selected === row.id ? 'rotate-180' : ''}`} />
                  </button>
                  {selected === row.id && <OriginalRecord accountID={accountID} recordID={row.id} />}
                </li>
              ))}
            </ul>
          )}
          {list.kind === 'ready' && (
            <Pagination page={page} pages={Math.ceil(list.data.total / PAGE_SIZE)} onPage={showPage} loading={changingPage}
              range={changingPage ? 'Loading sources…' : `${page * PAGE_SIZE + 1}–${page * PAGE_SIZE + list.data.data.length} of ${list.data.total}`} />
          )}
        </>
      )}
    </div>
  )
}

function OriginalRecord({ accountID, recordID }: { accountID: number; recordID: number }) {
  const [record, setRecord] = useState<Load<SourceRecordDetail>>({ kind: 'loading' })
  useEffect(() => {
    const controller = new AbortController()
    void getSourceRecord(accountID, recordID, controller.signal).then(
      (data) => { if (!controller.signal.aborted) setRecord({ kind: 'ready', data }) },
      () => { if (!controller.signal.aborted) setRecord({ kind: 'error' }) },
    )
    return () => controller.abort()
  }, [accountID, recordID])

  if (record.kind === 'loading') return <p role="status" className="px-3.5 pb-3.5 text-sub">Loading the original record…</p>
  if (record.kind === 'error') return <p role="alert" className="px-3.5 pb-3.5 text-loss">Could not load the original record. Close it and try again.</p>
  const row = record.data
  return (
    <div className="min-w-0 space-y-2 px-3.5 pb-3.5 text-[0.8125rem]">
      {row.first_seen_at && (
        <p className="text-sub">First received <time dateTime={row.first_seen_at}>{new Date(row.first_seen_at).toLocaleString()}</time>.
          {row.last_seen_at && row.last_seen_at !== row.first_seen_at && <> Last received <time dateTime={row.last_seen_at}>{new Date(row.last_seen_at).toLocaleString()}</time>.</>}
        </p>
      )}
      {row.supplemental_description && (
        <div>
          <p className="text-sub">Bank description received later on{' '}
            <time dateTime={row.supplemental_description.received_at}>{new Date(row.supplemental_description.received_at).toLocaleString()}</time>
          </p>
          <p className="whitespace-pre-wrap break-words">{row.supplemental_description.text}</p>
        </div>
      )}
      {row.entries.length > 0 && (
        <ul aria-label="Associated ledger entries">
          {row.entries.map((entry) => (
            <li key={entry.id}><DateDisplay value={entry.date} /> · <AmountDisplay amount={entry.amount} currency={entry.symbol} inflow />{entry.deleted && ' · Deleted'}</li>
          ))}
        </ul>
      )}
      <pre aria-label="Original record" className="max-h-52 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3 text-xs">{row.payload}</pre>
      {row.security && <details>
        <summary className="cursor-pointer text-accent">Original security</summary>
        <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3 text-xs">{row.security}</pre>
      </details>}
    </div>
  )
}
