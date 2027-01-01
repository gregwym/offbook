import { Fragment, type ReactNode } from 'react'
import { Banknote, CircleCheck, Clock, Info } from 'lucide-react'
import { sourceLabel } from '../../lib/balanceSource'
import { absDecimal, addDecimal, isZero, subDecimal } from '../../lib/decimal'
import { CURRENCY_SYMBOL, quantityText } from '../../lib/money'
import { formatReportedAt } from '../../lib/reportedBalance'
import { ASSET_KINDS, assetKindLabel } from '../../types/asset'
import type { LedgerTotal, ReconciliationCheckpoint, ReconciliationReport, RelatedEntry } from '../../types/reconciliation'
import { DateDisplay } from '../DateDisplay'
import { Summary } from '../Disclosure'
import { RowLink } from '../RowLink'
import { Stat, Stats } from '../Stats'
import { holdingRow, openDifferences, type Assets, type HoldingRow } from './holdings'
import { Quantity, type QuantityAsset } from './Quantity'

// Settling is the adjustment that the owner is looking at, if any.
export type Settling = {
  accountId: number
  // The report whose adjustment is shown, or all of them.
  preview: number | 'all' | null
  posting: boolean
  // An earlier answer changed here is not the current one yet.
  blocked: boolean
  onPreview: (target: number | 'all' | null) => void
  onConfirm: (checkpoints: ReconciliationCheckpoint[]) => void
}

const COLUMNS = '@2xl:grid-cols-[minmax(0,1.5fr)_repeat(3,minmax(0,1fr))]'
const PAD = 'px-3.5 md:px-5'

// HoldingReports sets every holding of a brokerage account beside its newest
// report: what is owned by class, then awards that no balance counts, then cash.
export function HoldingReports({ report, asset, settling }: { report: ReconciliationReport; asset: Assets; settling: Settling }) {
  const rows = (report.totals ?? []).map((total) => holdingRow(total, asset(total.asset_id), report))
  const kinds = [...ASSET_KINDS.filter((kind) => kind !== 'fiat'), 'fiat']
  const awards = rows.filter((row) => row.awards.length > 0)
  const group = (kind: string) => {
    const shown = rows.filter((row) => row.shown && (row.asset.kind || 'other') === kind).sort((a, b) => a.rank - b.rank)
    if (shown.length === 0) return null
    return (
      <section key={kind} aria-label={assetKindLabel(kind)}>
        <div className={`table-head grid min-h-9 items-center gap-x-4 border-t border-line ${PAD} ${COLUMNS}`}>
          <h3 className="text-inherit">{assetKindLabel(kind)}</h3>
          {['Reported', 'Ledger on report date', 'Difference'].map((title) => <span key={title} aria-hidden="true" className="hidden text-right @2xl:block">{title}</span>)}
        </div>
        <ul>{shown.map((row) => <Holding key={row.total.asset_id} row={row} settling={settling} />)}</ul>
      </section>
    )
  }
  return (
    <div className="@container">
      {kinds.slice(0, -1).map(group)}
      {awards.length > 0 && (
        <section aria-label="RSUs" className={`flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1.5 border-t border-line py-3 text-[0.8125rem] ${PAD}`}>
          <h3 className="text-sub"><b className="font-semibold text-ink">RSUs</b> · Not in your balance</h3>
          <ul className="flex basis-full flex-col gap-1.5 @2xl:basis-auto">
            {awards.flatMap((row) => row.awards.map((award) => (
              <li key={row.total.asset_id + award.status} className="flex justify-between gap-3 @2xl:justify-end">
                <span className="font-semibold text-ink wrap-anywhere">{row.asset.symbol}</span>
                <span className="text-right">{quantityText(award.quantity)} {award.status.toLowerCase()}</span>
              </li>
            )))}
          </ul>
        </section>
      )}
      {group('fiat')}
    </div>
  )
}

function Holding({ row, settling }: { row: HoldingRow; settling: Settling }) {
  const { asset, total, reported, checkpoint, earlier } = row
  const entered = total.entries > 0 || row.cash
  const hint = reported && holdingHint(row)
  return (
    <li className="border-t border-line py-4 wrap-anywhere first:border-t-0">
      <div className={`grid items-start gap-x-4 gap-y-3 ${PAD} ${COLUMNS}`}>
        <div className="flex min-w-0 items-center gap-3">
          <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-md bg-tint text-xs font-semibold text-accent">
            {row.cash ? <Banknote size={18} /> : asset.symbol.slice(0, 1)}
          </span>
          <div className="min-w-0">
            <h4 className="font-semibold text-ink">{asset.symbol}</h4>
            {reported && <p className="text-xs text-sub"><ReportSource report={reported} /></p>}
          </div>
        </div>
        <dl aria-label={`${asset.symbol} ledger and report`} className="grid gap-x-4 gap-y-2 @2xl:col-span-3 @2xl:grid-cols-subgrid">
          <Figure label="Reported"><Reported row={row} /></Figure>
          <Figure label="Ledger on report date" note={<>{row.held && `Includes ${quantityText(row.held)} unvested`}<Since total={total} ledger={reported?.ledger} asset={asset} after={row.held != null} /></>}>
            {entered ? <Quantity value={reported?.ledger ?? total.posted} asset={asset} /> : <Unknown>No transactions</Unknown>}
          </Figure>
          <Figure label="Difference" note={row.differs && sideOf(reported!.difference!, asset)}>
            <Comparison difference={reported?.difference} asset={asset} />
          </Figure>
        </dl>
      </div>
      {hint && (
        <p className="note mx-3.5 mt-3 flex gap-2.5 md:mx-5"><Info size={16} aria-hidden="true" className="mt-0.5 shrink-0" /><span className="min-w-0">{hint}</span></p>
      )}
      {checkpoint && <Settle cp={checkpoint} asset={asset} settling={settling} />}
      {earlier && (
        <>
          <div className="mt-3 px-3.5 md:px-5">
            <ReportInset title={<ReportSource report={earlier} />} reported={earlier.observed_quantity} asset={asset}>
              <InsetLine label="Ledger on report date"><Quantity value={earlier.ledger} asset={asset} /></InsetLine>
              <InsetLine label="Difference"><Comparison difference={earlier.difference} asset={asset} /></InsetLine>
            </ReportInset>
          </div>
          <Settle cp={earlier} asset={asset} settling={settling} />
        </>
      )}
      <Evidence transfers={(checkpoint ?? earlier)?.unmatched_transfers} entries={row.entries} asset={asset} accountId={settling.accountId} />
    </li>
  )
}

// holdingHint says what would make a holding comparable, or why its difference
// has no adjustment.
function holdingHint({ asset, total, reported, owned, differs, unknown, cash, checkpoint }: HoldingRow): ReactNode {
  if (!reported) return null
  if (reported.difference == null) {
    if (total.entries === 0 && !cash) {
      return <>Import a statement with {asset.symbol} transactions to compare the {unknown
        ? <Quantity value={reported.quantity} asset={asset} />
        : <Quantity value={owned} asset={asset} vested={reported.vesting_state != null && owned !== reported.quantity} />}.</>
    }
    if (unknown) return <>The report does not say how many {asset.symbol} shares have vested. A statement that lists them can settle this.</>
    return 'Check which closing-day entries belong to this statement.'
  }
  return differs && !checkpoint
    ? <>Review {asset.symbol} transactions. This report can’t be used to post an adjustment.</>
    : null
}

// Reported is what the report says is owned, or the whole of it while nobody
// knows how much that is.
function Reported({ row: { reported, asset, owned, awards, unknown } }: { row: HoldingRow }) {
  if (!reported) return <Unknown>No report yet</Unknown>
  if (awards.length === 0) return <Quantity value={reported.quantity} asset={asset} />
  const whole = awards.reduce((sum, award) => addDecimal(sum, award.quantity), owned)
  const parts = awards.map((award) => `${quantityText(award.quantity)} ${award.status.toLowerCase()}`)
  if (unknown) {
    const vested = isZero(owned) ? [] : [`${quantityText(owned)} vested`]
    return <><Quantity value={whole} asset={asset} /><Note>{[...vested, ...parts].join(' · ')}</Note></>
  }
  return <><Quantity value={owned} asset={asset} vested /><Note>{[`${quantityText(whole)} total`, ...parts].join(' · ')}</Note></>
}

// CashReports is the one line a bank or card account needs for each currency.
export function CashReports({ report, asset, primary, settling }: { report: ReconciliationReport; asset: Assets; primary: number; settling: Settling }) {
  const card = report.statement_status === 'unverified'
  const totals = report.totals ?? []
  return totals.map((total) => {
    const unit = asset(total.asset_id)
    const checkpoints = report.checkpoints.filter((cp) => cp.asset_id === total.asset_id)
    const closing = (cp: ReconciliationCheckpoint) => cp.resolution != null || cp.report_kind === 'closing'
    // A linked card is settled by its statement, so what the bank says today
    // proves nothing. It stands beside the last statement instead.
    const cp = card ? checkpoints.find((c) => !closing(c)) : checkpoints[0]
    const statement = card ? checkpoints.find(closing) : undefined
    const waiting = report.open_difference != null && total.asset_id === primary
    const open = openDifferences(report).find((c) => c.asset_id === total.asset_id)
    return (
      <div key={total.asset_id} className="border-t border-line py-4 wrap-anywhere">
        <div className={`space-y-3 ${PAD}`}>
          {totals.length > 1 && <h3 className="font-semibold text-ink">{unit.symbol}</h3>}
          <Stats label={`${unit.symbol} ledger and report`}>
            <Stat label="Reported">{cp ? <Quantity value={cp.observed_quantity} asset={unit} /> : <Unknown>No report yet</Unknown>}</Stat>
            <Stat label="Your ledger"><Quantity value={cp?.ledger ?? total.posted} asset={unit} /></Stat>
            <Stat label="Difference">
              {card && cp?.difference != null && (waiting || isZero(cp.difference))
                ? isZero(cp.difference) ? 'None' : <Quantity value={cp.difference} asset={unit} showPlus />
                : <Comparison difference={cp?.cutoff_uncertain ? undefined : cp?.difference} asset={unit} />}
            </Stat>
          </Stats>
          <p className="text-xs text-sub empty:hidden">
            {cp && <ReportSource report={cp} />}
            <Since total={total} ledger={cp?.ledger} asset={unit} after={cp != null} />
          </p>
          {waiting && <p className="text-[0.8125rem] text-body">Waiting for this period’s statement. Import it to find entries the bank sent twice. Nothing is adjusted until then.</p>}
          {!card && cp?.cutoff_uncertain && <p className="text-[0.8125rem] text-warn">Check which closing-day entries belong to this statement.</p>}
          {statement && (
            <ReportInset title={<>Statement · <DateDisplay value={statement.as_of} /></>} reported={statement.observed_quantity} asset={unit}>
              <InsetLine label="Ledger at close"><Quantity value={statement.ledger} asset={unit} /></InsetLine>
              {statement.cutoff_uncertain ? <dt className="col-span-2 text-warn">Check closing-day entries</dt> : (
                <>
                  <InsetLine label="Difference">{statement.difference != null && isZero(statement.difference) ? 'None' : <Comparison difference={statement.difference} asset={unit} />}</InsetLine>
                  {statement.ledger && <InsetLine label="Posted after close"><Quantity value={subDecimal(total.posted, statement.ledger)} asset={unit} /></InsetLine>}
                </>
              )}
            </ReportInset>
          )}
          {open && open !== cp && (
            <ReportInset title={<ReportSource report={open} />} reported={open.observed_quantity} asset={unit}>
              <InsetLine label="Ledger on report date"><Quantity value={open.ledger} asset={unit} /></InsetLine>
              <InsetLine label="Difference"><Comparison difference={open.difference} asset={unit} /></InsetLine>
            </ReportInset>
          )}
        </div>
        {open && (
          <>
            <Settle cp={open} asset={unit} settling={settling} />
            <Evidence transfers={open.unmatched_transfers} entries={report.related?.[total.asset_id] ?? []} asset={unit} accountId={settling.accountId} />
          </>
        )}
      </div>
    )
  })
}

// ReportInset is a second report of an asset, with its own figures.
function ReportInset({ title, reported, asset, children }: { title: ReactNode; reported: string; asset: QuantityAsset; children: ReactNode }) {
  return (
    <dl className="inset grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-1 text-[0.8125rem]">
      <dt className="font-medium text-ink">{title}</dt>
      <dd className="text-right font-medium text-ink"><Quantity value={reported} asset={asset} /></dd>
      {children}
    </dl>
  )
}

function InsetLine({ label, children }: { label: string; children: ReactNode }) {
  return <><dt className="text-sub">{label}</dt><dd className="text-right">{children}</dd></>
}

// Figure takes a line of its own on a phone, with its name on the left. Wider,
// the name is the head of the column.
function Figure({ label, note, children }: { label: string; note?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3 @2xl:block">
      <dt className="text-[0.8125rem] text-sub @2xl:sr-only">{label}</dt>
      <dd className="min-w-0 text-right text-base font-semibold tracking-tight text-ink">{children}{note && <Note>{note}</Note>}</dd>
    </div>
  )
}

const Note = ({ children }: { children: ReactNode }) => <span className="block text-xs font-normal tracking-normal text-sub empty:hidden">{children}</span>
const Unknown = ({ children }: { children: ReactNode }) => <span className="text-sm font-normal tracking-normal text-body">{children}</span>
const ReportSource = ({ report }: { report: { source: string; as_of: string } }) => <>{sourceLabel(report.source)} · {formatReportedAt(report.as_of)}</>

// Since says what the ledger holds today when that is not what is compared.
function Since({ total, ledger, asset, after }: { total: LedgerTotal; ledger: string | undefined; asset: QuantityAsset; after?: boolean }) {
  const facts = [
    ledger != null && !isZero(subDecimal(ledger, total.posted)) && <>Posted today <Quantity value={total.posted} asset={asset} /></>,
    !isZero(total.pending) && <>Pending <Quantity value={total.pending} asset={asset} /></>,
  ].filter(Boolean)
  return facts.map((fact, i) => <Fragment key={i}>{(after || i > 0) && ' · '}{fact}</Fragment>)
}

function Comparison({ difference, asset }: { difference: string | undefined; asset: QuantityAsset }) {
  if (difference == null) return <span className="inline-flex items-center gap-1.5 text-sm font-medium tracking-normal text-sub"><Clock size={15} aria-hidden="true" />Can’t compare yet</span>
  if (isZero(difference)) return <span className="inline-flex items-center gap-1.5 text-gain"><CircleCheck size={15} aria-hidden="true" />Matched</span>
  return <span className="text-warn"><Quantity value={difference} asset={asset} showPlus /></span>
}

function sideOf(difference: string, asset: QuantityAsset): string {
  if (difference.startsWith('-')) return 'More in your ledger'
  return `${asset.kind === 'fiat' || asset.kind === 'crypto' ? 'Less' : 'Fewer'} in your ledger`
}

// Settle offers the adjustment that would close a difference, after a look at
// what it changes.
function Settle({ cp, asset, settling: { preview, posting, blocked, onPreview, onConfirm } }: { cp: ReconciliationCheckpoint; asset: QuantityAsset; settling: Settling }) {
  if (preview === 'all') return null
  const day = cp.as_of.slice(0, 10)
  return (
    <div className="mx-3.5 mt-3 space-y-3 text-[0.8125rem] md:mx-5">
      {!cp.can_confirm ? <p>Review the existing entry or wait for a new report before adjusting.</p> : preview === cp.observation_id ? (
        <div className="note note-warn space-y-3">
          {cp.split && <p>It looks like a {splitName(cp)}. The price and the cash in the report agree with that.</p>}
          <p>
            <b className="font-semibold"><Adjustment cp={cp} asset={asset} />{!cp.split && <> on <DateDisplay value={day} /></>}.</b> Today’s ledger will change from <Today cp={cp} asset={asset} to=" to " />.
          </p>
          <p>{cp.split ? 'The split counts from the day the bank first reported it. It is no deposit, income or gain.' : 'Net worth changes from that date. Income and spending stay the same.'}</p>
          <div className="flex flex-wrap gap-2">
            <button type="button" disabled={posting || blocked} onClick={() => onConfirm([cp])} className="btn btn-primary">{posting ? 'Recording…' : cp.split ? 'Confirm split' : 'Confirm adjustment'}</button>
            <button type="button" disabled={posting} onClick={() => onPreview(null)} className="btn">Cancel</button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <p className="text-sub">{cp.split ? `Looks like a ${splitName(cp)}.` : 'Check for missing, pending or duplicate transactions first.'}</p>
          <button type="button" disabled={posting || blocked} onClick={() => onPreview(cp.observation_id)} className="btn">{cp.split ? 'Preview split' : 'Preview adjustment'}</button>
        </div>
      )}
    </div>
  )
}

const splitName = ({ split }: ReconciliationCheckpoint) => `stock split, ${split!.after} for ${split!.before}`

const money = (asset: QuantityAsset) => CURRENCY_SYMBOL[asset.symbol] != null

function Adjustment({ cp, asset }: { cp: ReconciliationCheckpoint; asset: QuantityAsset }) {
  const difference = cp.difference!
  if (asset.kind === 'fiat' || asset.kind === 'crypto') return <>Post <Quantity value={difference} asset={asset} /></>
  const size = absDecimal(difference)
  return <>{difference.startsWith('-') ? 'Remove' : 'Add'} {quantityText(size)} {asset.symbol} {size === '1' ? 'share' : 'shares'}</>
}

function Today({ cp, asset, to }: { cp: ReconciliationCheckpoint; asset: QuantityAsset; to: string }) {
  return <>{money(asset) ? <Quantity value={cp.current} asset={asset} /> : quantityText(cp.current ?? '0')}{to}<Quantity value={cp.after} asset={asset} /></>
}

// SettleAll posts every adjustment that can be posted in one step, such as the
// holdings of a newly imported file.
export function SettleAll({ checkpoints, asset, settling: { preview, posting, blocked, onPreview, onConfirm } }: { checkpoints: ReconciliationCheckpoint[]; asset: Assets; settling: Settling }) {
  const count = checkpoints.length
  if (preview !== 'all') {
    return (
      <div className={`pb-3 ${PAD}`}>
        <button type="button" disabled={posting || blocked} onClick={() => onPreview('all')} className="btn btn-sm">Preview all adjustments</button>
      </div>
    )
  }
  return (
    <section aria-labelledby="all-adjustments" className="note note-warn mx-3.5 mb-3.5 md:mx-5 md:mb-5">
      <h3 id="all-adjustments" className="font-semibold text-inherit">{count} adjustments</h3>
      <ul className="mt-2">
        {checkpoints.map((cp) => {
          const unit = asset(cp.asset_id)
          return (
            <li key={cp.observation_id} className="flex items-baseline justify-between gap-3 border-t border-line py-2">
              <span className="min-w-0 wrap-anywhere"><b className="font-semibold">{unit.symbol}</b><Note><DateDisplay value={cp.as_of} /></Note></span>
              <span className="text-right font-semibold"><Quantity value={cp.difference} asset={unit} showPlus /><Note>Today <Today cp={cp} asset={unit} to=" → " /></Note></span>
            </li>
          )
        })}
      </ul>
      <p className="border-t border-line pt-2">Each adjustment changes net worth from its report date. Income and spending stay the same.</p>
      <div className="mt-3 flex flex-wrap gap-2">
        <button type="button" disabled={posting || blocked} onClick={() => onConfirm(checkpoints)} className="btn btn-primary">{posting ? 'Recording…' : `Confirm ${count} adjustments`}</button>
        <button type="button" disabled={posting} onClick={() => onPreview(null)} className="btn">Cancel</button>
      </div>
    </section>
  )
}

// Evidence lists the entries that may explain a difference. It changes nothing.
function Evidence({ transfers = [], entries, asset, accountId }: {
  transfers?: ReconciliationCheckpoint['unmatched_transfers']
  entries: RelatedEntry[]
  asset: QuantityAsset
  accountId: number
}) {
  if (transfers.length + entries.length === 0) return null
  return (
    <div className="mx-3.5 mt-4 -mb-4 border-t border-line md:mx-5">
      {transfers.length > 0 && (
        <ul aria-label={`Unmatched ${asset.symbol} transfers`} className="-mr-1.5 max-h-72 overflow-auto pr-1.5">
          {transfers.map((t) => (
            <Entry key={t.id} accountId={accountId} id={t.id} title="Unmatched transfer" name={t.description || 'Transfer'} date={t.date} amount={t.amount} asset={asset} />
          ))}
        </ul>
      )}
      {entries.length > 0 && (
        <details className={`group ${transfers.length > 0 ? 'border-t border-line' : ''}`}>
          <Summary flush>Related transactions ({entries.length})</Summary>
          <ul className="-mr-1.5 max-h-72 overflow-auto border-t border-line pr-1.5">
            {entries.map((r) => (
              <Entry
                key={r.id}
                accountId={accountId}
                id={r.id}
                name={r.description || sourceLabel(r.source)}
                date={r.date}
                amount={r.amount}
                asset={asset}
                facts={[sourceLabel(r.source), r.pending && 'Pending', r.late && 'Arrived late', r.possible_duplicate && 'Possible duplicate']}
              />
            ))}
          </ul>
        </details>
      )}
    </div>
  )
}

// Entry is one transaction that bears on a difference; the row opens it.
function Entry({ accountId, id, title, name, date, amount, asset, facts = [] }: {
  accountId: number
  id: number
  // What the entry is here, before its own name.
  title?: string
  name: string
  date: string
  amount: string
  asset: QuantityAsset
  facts?: (string | false | undefined)[]
}) {
  return (
    <li className="relative flex items-center gap-3 border-t border-line py-2.5 text-[0.8125rem] first:border-t-0 hover:bg-canvas">
      <div className="min-w-0 flex-1">
        <div className="font-medium text-ink">{title ?? name}</div>
        <div className="text-xs text-sub">{[title && name, <DateDisplay value={date} />, ...facts].filter(Boolean).map((fact, i) => <Fragment key={i}>{i > 0 && ' · '}{fact}</Fragment>)}</div>
      </div>
      <span className="font-medium text-ink"><Quantity value={amount} asset={asset} /></span>
      <RowLink wide to={`/accounts/${accountId}?transaction=${id}`} label={`Open ${name} ${date}`} />
    </li>
  )
}

