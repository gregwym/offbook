import type { ReactNode } from 'react'
import { DateDisplay } from './DateDisplay'
import { furtherOff, openAdjustments, sortLines } from './import/decisions'
import { isZero } from '../lib/decimal'
import { sourceLabel } from '../lib/balanceSource'
import type { Account } from '../types/account'
import type { Candidate, ImportReview, ImportResult, ImportRowResult, OpeningChange } from '../types/transaction'

function include(ids: number[] = [], id: number, enabled: boolean) {
  const others = ids.filter((v) => v !== id)
  return enabled ? [...others, id] : others
}

export function MatchOptions({ candidates, distinct, cash }: { candidates?: Candidate[]; distinct: boolean; cash?: string }) {
  return <>
    <option value={0}>Not sure yet</option>
    {/* A trade and units without cash are never the same entry. */}
    {candidates?.map((c) => <option key={c.id} value={c.id} disabled={c.pending || (!!c.cash && !cash)}>
      Same as #{(c.entries ?? [c.id]).join(' + #')} · {sourceLabel(c.source)} · {c.description}{c.total && ` · ${c.total} shares on ${c.day}`}{c.cash && ` · cash ${c.cash}`}{c.pending && ' (pending)'}
    </option>)}
    {distinct && <option value={-1}>A different transaction, add it</option>}
  </>
}

type Props = {
  result: ImportResult
  review: ImportReview
  account?: Account
  busy: boolean
  revise: (review: ImportReview) => void
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

// reported says whether the file gives the balance at one end of its period.
// Statements settle a bank or card account without the owner's help.
const reported = (result: ImportResult, activity: 'opening' | 'closing') =>
  !result.balance && (result.rows.some((r) => r.status === 'report' && r.activity === activity) ||
    (activity === 'opening' ? !!result.checks?.some((c) => c.state === 'matched') : !!result.closing_balance))

const assetName = (v: OpeningChange) => v.symbol ?? `Asset #${v.asset_id}`

function LineText({ row, account }: { row: ImportRowResult; account?: Account }) {
  return <p className="wrap-anywhere">
    <DateDisplay value={row.date} /> · {row.description} · <strong className="text-ink">{row.amount} {row.symbol || row.currency || account?.currency}</strong>
    {row.cash && <> · cash {row.cash}</>} <span className="text-xs text-sub">(line {row.line})</span>
  </p>
}

function Line({ row: r, result, review, account, revise }: Omit<Props, 'busy'> & { row: ImportRowResult }) {
  const lines = r.together ?? [r.line]
  if (r.line !== lines[0]) return null
  const choice = r.match ?? review.matches?.[r.line] ?? 0
  const match = r.candidates?.find((c) => c.id === r.match)
  const added = !!review.not_covered?.includes(r.line)
  return <div className="space-y-1 py-2">
    {result.rows.filter((row) => lines.includes(row.line)).map((row) => <LineText key={row.line} row={row} account={account} />)}
    {match?.total && <p className="text-ink">
      {lines.length > 1 ? 'These lines add up to' : 'This line is'} <strong>{match.total} {r.symbol}</strong>, which the bank already recorded{match.entries && ` as ${match.entries.length} entries`} on <DateDisplay value={match.day} />. The shares count once.
    </p>}
    {!r.conflict && !!r.candidates?.length && <>
      {!match && <p className="text-ink">{r.cash
        ? 'Your ledger has the same units on this day with different cash. Is it the same trade?'
        : 'Your ledger may have this already. Is it the same transaction?'}</p>}
      <select aria-label={`Handle ${lines.length > 1 ? 'lines' : 'line'} ${lines.join(', ')}`} className="input w-full" value={choice}
        onChange={(e) => revise({ ...review, matches: { ...review.matches, ...Object.fromEntries(lines.map((n) => [n, Number(e.target.value)])) } })}>
        <MatchOptions candidates={r.candidates} cash={r.cash} distinct />
      </select>
    </>}
    {r.same_day && !r.match && (!r.candidates?.length || choice < 0) && <>
      <p className="text-ink">Your bank first reported a balance on this day. Did that balance include this?</p>
      <select aria-label={`Balance for line ${r.line}`} className="input w-full" value={added ? 'after' : ''}
        onChange={(e) => revise({ ...review, not_covered: include(review.not_covered, r.line, e.target.value === 'after') })}>
        <option value="">Yes, or not sure: leave it out</option>
        <option value="after">No, it came later: add it to the balance</option>
      </select>
    </>}
    {r.early && !r.same_day && !r.match && r.status === 'new' && <label className="flex items-start gap-2 text-xs"><input type="checkbox" className="mt-0.5" checked={added}
      onChange={(e) => revise({ ...review, not_covered: include(review.not_covered, r.line, e.target.checked) })} /> The bank’s first balance missed this. Add it to today’s balance.</label>}
    {r.restored && <p className="text-xs">This entry was left out before. It counts again.</p>}
    {r.error && (r.conflict || (!r.candidates?.length && !r.same_day)) && <p className="text-warn">{r.error}</p>}
  </div>
}

// ImportDecisions asks what only the owner knows. What Offbook settled itself
// is in ImportDetails.
export function ImportDecisions({ result, review, account, busy, revise }: Props) {
  const { asked, held } = sortLines(result, review)
  const waiting = asked.some((r) => r.status === 'review')
  const changes = result.changes?.filter((c) => c.blocked || openAdjustments(c).length > 0) ?? []
  // Nothing is held back when the statement proves its own opening.
  const complete = review.derive || (reported(result, 'opening') && (review.complete || result.changes?.some((c) => c.blocked)))
  if (!asked.length && !changes.length && !result.absent && !complete) return null
  return <fieldset disabled={busy} className="space-y-3 text-sm" aria-busy={busy}>
    {!!asked.length && <section aria-label="Already in your ledger?" className={`rounded-lg border px-3 pt-2.5 text-body ${waiting ? 'border-warn/30 bg-warn-wash' : 'border-line'}`}>
      <h3 className="font-medium text-ink">Already in your ledger?</h3>
      {waiting && <p className="text-xs">Lines without an answer are not imported. You can answer later on the account’s Reconcile page.</p>}
      <div className="max-h-96 divide-y divide-line overflow-auto">
        {asked.map((row) => <Line key={row.line} {...{ row, result, review, account, revise }} />)}
      </div>
    </section>}
    {changes.map((v) => <section key={v.asset_id} className="note note-warn space-y-2">
      <h3 className="font-semibold">Starting balance of {assetName(v)}</h3>
      {v.blocked && <p>{v.blocked}. {held.length > 0 ? `${plural(held.length, 'line is', 'lines are')} not imported until this is settled.` : 'It stays as it is.'}</p>}
      {openAdjustments(v).map((a) => <div key={a.id}>
        <p><DateDisplay value={a.day} /> · Adjustment #{a.id} · {a.before} → {a.after}{isZero(a.after) && ' (withdrawn)'}</p>
        <p className="text-xs">{a.reason}</p>
        <select aria-label={`Adjustment #${a.id}`} className="input mt-1 w-full"
          value={review.related?.includes(a.id) ? 'related' : review.independent?.includes(a.id) ? 'independent' : ''}
          onChange={(e) => revise({ ...review, related: include(review.related, a.id, e.target.value === 'related'), independent: include(review.independent, a.id, e.target.value === 'independent') })}>
          <option value="">Not sure yet</option>
          {a.observation_id && <option value="related">The statement explains this adjustment</option>}
          <option value="independent">It has another reason, keep it</option>
        </select>
      </div>)}
    </section>)}
    {complete && <label className="flex items-start gap-2"><input type="checkbox" className="mt-0.5" checked={!!review.complete}
      onChange={(e) => revise({ ...review, complete: e.target.checked })} /> The file lists everything that happened in its period.</label>}
    {result.absent && <section aria-label="Holdings not in this file" className="space-y-2 rounded-lg border border-line p-3 text-body">
      <h3 className="font-medium text-ink">Not in this file</h3>
      <p className="break-words">{result.absent.map((h) => `${h.symbol} (${h.quantity})`).join(', ')}</p>
      <label className="flex items-start gap-2"><input type="checkbox" className="mt-0.5 shrink-0" checked={!!review.absent_sold}
        onChange={(e) => revise({ ...review, absent_sold: e.target.checked })} /><span>The file lists everything this account holds, so {result.absent.length === 1 ? 'this was' : 'these were'} sold. Save {result.absent.length === 1 ? 'it' : 'them'} as 0.</span></label>
      {!review.absent_sold && <p className="text-xs text-sub">If the file is only part of the account, leave this unchecked and nothing changes for {result.absent.length === 1 ? 'it' : 'them'}.</p>}
    </section>}
  </fieldset>
}

// ImportDetails keeps what needs no answer, folded, to look up or correct.
export function ImportDetails({ result, review, account, busy, revise, children }: Props & { children?: ReactNode }) {
  const { found, covered, held, stuck } = sortLines(result, review)
  const derive = reported(result, 'closing') && !reported(result, 'opening')
  const list = (lines: ImportRowResult[]) => <div className="divide-y divide-line">
    {lines.map((row) => <Line key={row.line} {...{ row, result, review, account, revise }} />)}
  </div>
  const one = covered.length === 1
  return <fieldset disabled={busy} aria-busy={busy} className="space-y-2 text-sm empty:hidden">
    {!!stuck.length && <Fold open title={plural(stuck.length, 'line cannot be imported', 'lines cannot be imported')}>{list(stuck)}</Fold>}
    {!!found.length && <Fold title={plural(found.length, 'line is in your ledger already', 'lines are in your ledger already')}>{list(found)}</Fold>}
    {!!covered.length && <Fold title={plural(covered.length, 'line fills in the past', 'lines fill in the past')}>
      <p className="pt-2 text-xs text-sub">{one ? 'It is' : 'They are'} from before the bank’s first balance, which includes {one ? 'it' : 'them'} already.{!result.moved?.length && ' Today’s balance stays as it is.'}</p>
      {list(covered)}
    </Fold>}
    {!!held.length && <Fold title={plural(held.length, 'line waits for a starting balance', 'lines wait for a starting balance')}>
      {held.map((row) => <LineText key={row.line} row={row} account={account} />)}
    </Fold>}
    {(!!result.changes?.length || derive) && <Fold title="Past balances">
      <OpeningEffects changes={result.changes} />
      {derive && <label className="flex items-start gap-2 py-2"><input type="checkbox" className="mt-0.5" checked={!!review.derive}
        onChange={(e) => revise({ ...review, derive: e.target.checked })} /> Work out the starting balance from the closing balance in this file</label>}
    </Fold>}
    {children}
  </fieldset>
}

export function Fold({ title, open, children }: { title: string; open?: boolean; children: ReactNode }) {
  return <details open={open} className="rounded-lg border border-line px-3 text-body">
    <summary className="cursor-pointer py-2.5">{title}</summary>
    <div className="max-h-96 overflow-auto border-t border-line">{children}</div>
  </details>
}

// OpeningEffects says how starting balances move. A past report is only worth a
// line when its gap to the ledger changes.
export function OpeningEffects({ changes }: { changes?: OpeningChange[] }) {
  return changes?.map((v) => {
    const moved = (v.effects ?? []).filter((p) => p.before_difference !== p.difference)
    const same = (v.effects?.length ?? 0) - moved.length
    return <section key={v.asset_id} className="w-full space-y-1 py-2 text-xs tabular-nums">
      <h3 className="font-semibold text-ink">{assetName(v)}</h3>
      {v.blocked
        ? <p>The starting balance stays {v.before}.</p>
        : <p>Starting balance: {v.before} on <DateDisplay value={v.day} /> → {v.after} on <DateDisplay value={v.start} /></p>}
      {v.adjustments?.filter((a) => a.before !== a.after).map((a) => <p key={a.id}><DateDisplay value={a.day} /> · Adjustment #{a.id} · {a.before} → {a.after}{isZero(a.after) && ' (withdrawn)'}</p>)}
      {moved.map((p) => <p key={p.id} className={furtherOff(p) ? 'text-warn' : undefined}>
        <DateDisplay value={p.day} /> · bank reported {p.reported} · gap {p.before_difference} → {p.difference}
      </p>)}
      {same > 0 && <p className="text-sub">{same === 1 ? '1 past report is' : `${same} past reports are`} not affected.</p>}
    </section>
  })
}
