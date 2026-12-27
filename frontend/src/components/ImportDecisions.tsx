import { DateDisplay } from './DateDisplay'
import type { Account } from '../types/account'
import type { Candidate, ImportReview, ImportResult, OpeningChange } from '../types/transaction'

function include(ids: number[] = [], id: number, enabled: boolean) {
  const others = ids.filter((v) => v !== id)
  return enabled ? [...others, id] : others
}

export function MatchOptions({ candidates, distinct }: { candidates?: Candidate[]; distinct: boolean }) {
  return <>
    <option value={0}>Leave for review</option>
    {candidates?.map((c) => <option key={c.id} value={c.id} disabled={c.pending}>
      Link #{c.id} · {c.source} · {c.description}{c.total && ` · ${c.total} shares on ${c.day}`}{c.pending && ' (pending)'}
    </option>)}
    {distinct && <option value={-1}>Record as a separate transaction</option>}
  </>
}

type Props = {
  result: ImportResult
  review: ImportReview
  account?: Account
  busy: boolean
  revise: (review: ImportReview) => void
}

export function ImportDecisions({ result, review, account, busy, revise }: Props) {
  const overlaps = result.rows.filter((r) => r.candidates?.length || r.early || r.status === 'review')
  // On a card statement most lines are in the ledger already. Those that found
  // their entry are there to look up, not to review.
  const found = account?.account_type === 'credit_card' ? overlaps.filter((r) => r.match && !r.early && !r.error && !r.restored) : []
  // What happened before the report behind the opening comes out of it. There is
  // nothing to choose either, unless an entry was missing from the opening.
  const covered = overlaps.filter((r) => r.early && r.status === 'new' && !r.candidates?.length && !r.error)
  const rows = overlaps.filter((r) => !found.includes(r) && !covered.includes(r))
  const opening = !result.balance && (result.rows.some((r) => r.status === 'report' && r.activity === 'opening') || !!result.checks?.some((c) => c.state === 'matched'))
  // Statements settle a bank or card account without the owner's help.
  const closing = !result.balance && (result.rows.some((r) => r.status === 'report' && r.activity === 'closing') || !!result.closing_balance)
  if (!overlaps.length && !result.changes?.length && !closing && !result.absent) return null
  const text = (r: ImportResult['rows'][number]) => <p key={r.line}>Line {r.line} · <DateDisplay value={r.date} /> · {r.description} · <strong>{r.amount} {r.symbol ?? account?.currency}</strong></p>
  // One choice settles all the lines of a total.
  const total = (r: ImportResult['rows'][number], lines: number[]) => {
    const found = r.candidates?.find((c) => c.id === r.match)
    return <div key={r.line} className="space-y-1 py-2">
      {rows.filter((row) => lines.includes(row.line)).map(text)}
      <p className="text-ink">{found
        ? <>{lines.length > 1 ? 'These lines add up to' : 'This line is'} <strong>{found.total} {r.symbol}</strong>, which the bank already recorded on <DateDisplay value={found.day} />. The shares count once.</>
        : 'The bank may have recorded this already, so choose here.'}</p>
      <select aria-label={`Handle ${lines.length > 1 ? 'lines' : 'line'} ${lines.join(', ')}`} className="input w-full"
        value={r.match ?? review.matches?.[r.line] ?? 0}
        onChange={(e) => revise({ ...review, matches: { ...review.matches, ...Object.fromEntries(lines.map((n) => [n, Number(e.target.value)])) } })}>
        <MatchOptions candidates={r.candidates} distinct />
      </select>
    </div>
  }
  const line = (r: ImportResult['rows'][number]) => r.together ? r.line === r.together[0] && total(r, r.together) : <div key={r.line} className="space-y-1 py-2">
    {text(r)}
    {!r.conflict && (r.candidates?.length || r.status === 'review' || review.matches?.[r.line]) ?
      <select aria-label={`Handle line ${r.line}`} className="input w-full"
        value={r.match ?? review.matches?.[r.line] ?? 0}
        onChange={(e) => revise({ ...review, matches: { ...review.matches, [r.line]: Number(e.target.value) } })}>
        <MatchOptions candidates={r.candidates} distinct />
      </select> : null}
    {r.early && !r.match && <label className="flex items-start gap-2"><input type="checkbox" className="mt-0.5" checked={!!review.not_covered?.includes(r.line)}
      onChange={(e) => revise({ ...review, not_covered: include(review.not_covered, r.line, e.target.checked) })} /> This entry was missing from the opening. Let it change later balances.</label>}
    {r.restored && <p className="text-xs">This entry was left out before. It counts again.</p>}
    {r.error && <p className="text-warn">{r.error}</p>}
  </div>
  const settled = (lines: ImportResult['rows'], where: string) => !!lines.length && <details className="rounded-lg border border-line px-3 text-body">
    <summary className="cursor-pointer py-2.5">{lines.length} {lines.length === 1 ? 'line is' : 'lines are'} {where}</summary>
    <div className="max-h-72 divide-y divide-line overflow-auto border-t border-line">{lines.map(line)}</div>
  </details>
  return <fieldset disabled={busy} className="space-y-3 text-sm" aria-busy={busy}>
    {!!rows.length && <div className="note note-warn">
      <h3 className="pt-3 font-medium">Check overlapping activity</h3>
      <p className="pb-2 text-xs">Rows left for review keep their evidence without posting. A match adds evidence to the existing entry.</p>
      <div className="max-h-72 divide-y divide-warn/30 overflow-auto">
        {rows.map(line)}
      </div>
    </div>}
    {settled(found, 'in your ledger already')}
    {settled(covered, 'part of the opening already')}
    {result.absent && <section aria-label="Holdings not in this file" className="space-y-2 rounded-lg border border-line p-3 text-body">
      <h3 className="font-medium text-ink">Not in this file</h3>
      <p className="break-words">{result.absent.map((h) => `${h.symbol} (${h.quantity})`).join(', ')}</p>
      <label className="flex items-start gap-2"><input type="checkbox" className="mt-0.5 shrink-0" checked={!!review.absent_sold}
        onChange={(e) => revise({ ...review, absent_sold: e.target.checked })} /><span>The file lists everything this account holds, so {result.absent.length === 1 ? 'this was' : 'these were'} sold. Save {result.absent.length === 1 ? 'it' : 'them'} as 0.</span></label>
      {!review.absent_sold && <p className="text-xs text-sub">If the file is only part of the account, leave this unchecked and nothing changes for {result.absent.length === 1 ? 'it' : 'them'}.</p>}
    </section>}
    {closing && !opening && <label className="flex items-start gap-2"><input type="checkbox" className="mt-0.5" checked={!!review.derive}
      onChange={(e) => revise({ ...review, derive: e.target.checked })} /> Use the dated closing balance to check the opening</label>}
    {/* Nothing is held back when the statement proves its own opening. */}
    {(review.derive || opening && (review.complete || result.changes?.some((c) => c.blocked))) && <label className="flex items-start gap-2"><input type="checkbox" className="mt-0.5" checked={!!review.complete}
      onChange={(e) => revise({ ...review, complete: e.target.checked })} /> I verified the entire period, including cutoff dates, with no missing or unresolved activity.</label>}
    <OpeningEffects changes={result.changes} account={account} review={review} revise={revise} />
  </fieldset>
}

export function OpeningEffects({ changes, account, review, revise }: { changes?: OpeningChange[] } & Partial<Pick<Props, 'account' | 'review' | 'revise'>>) {
  return changes?.map((v) => <section key={v.asset_id} className="note w-full space-y-2 tabular-nums">
    <h3 className="font-semibold">Opening · {account?.primary_quote_asset_id === v.asset_id ? account.currency : account?.positions?.find((p) => p.asset_id === v.asset_id)?.symbol ?? `Asset #${v.asset_id}`}</h3>
    <p><DateDisplay value={v.day} /> · {v.before} → <DateDisplay value={v.start} /> · {v.after}</p>
    <p>{v.proof ?? <>Already included before <DateDisplay value={v.anchor} />. Missing months remain unverified.</>}</p>
    {v.blocked && <p className="font-semibold text-warn">Preview only. No opening or adjustment will change. {v.blocked}.</p>}
    {v.adjustments?.map((a) => <div key={a.id}>
      <p><DateDisplay value={a.day} /> · Adjustment #{a.id} · {a.before} → {a.after}{a.after === '0' && ' (withdrawn)'}</p>
      <p className="text-xs">{a.reason}</p>
      {review && revise && a.reason !== 'Unchanged' && <select aria-label={`Adjustment #${a.id}`} className="input mt-1 w-full"
        value={review.related?.includes(a.id) ? 'related' : review.independent?.includes(a.id) ? 'independent' : ''}
        onChange={(e) => revise({ ...review, related: include(review.related, a.id, e.target.value === 'related'), independent: include(review.independent, a.id, e.target.value === 'independent') })}>
        <option value="">Unverified · defer this group</option>
        {a.observation_id && <option value="related">The statement proves this covered the same difference</option>}
        <option value="independent">Separate reason · keep the adjustment</option>
      </select>}
    </div>)}
    <ul className="max-h-44 divide-y overflow-auto text-xs">
      {v.effects?.map((p) => <li key={p.id} className="py-1"><DateDisplay value={p.day} /> · Reported {p.reported} · Ledger {p.before} → {p.after} · Gap {p.before_difference} → {p.difference}{p.original && ` · Previously confirmed: ${p.original}`}</li>)}
    </ul>
    <p className="font-medium">Current ledger {v.current} → {v.proposed}</p>
  </section>)
}
