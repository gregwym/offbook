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
      Link #{c.id} · {c.source} · {c.description}{c.pending && ' (pending)'}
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
  const rows = result.rows.filter((r) => r.candidates?.length || r.early || r.status === 'review')
  // Don't propose a group when either side could refer to several occurrences.
  const uses = new Map<number, number>()
  for (const r of rows) for (const c of r.candidates ?? []) uses.set(c.id, (uses.get(c.id) ?? 0) + 1)
  const suggestions = rows.flatMap((r) => {
    const c = r.candidates?.[0]
    if (r.status !== 'review' || review.matches?.[r.line] != null || !c || c.pending || r.cash ||
        r.candidates?.length !== 1 || uses.get(c.id) !== 1 || !r.description || r.description !== c.description) return []
    return [[r.line, c.id]]
  })
  const opening = result.rows.some((r) => r.status === 'report' && r.activity === 'opening')
  const closing = result.rows.some((r) => r.status === 'report' && r.activity === 'closing') || !!result.closing_balance
  if (!rows.length && !result.changes?.length && !closing) return null
  return <fieldset disabled={busy} className="space-y-3 text-sm" aria-busy={busy}>
    {!!rows.length && <div className="rounded-lg border border-amber-200 bg-amber-50 px-3">
      <h3 className="pt-3 font-medium">Check overlapping activity</h3>
      <p className="pb-2 text-xs">Rows left for review keep their evidence without posting. A match adds evidence to the existing entry.</p>
      {suggestions.length > 1 && <button type="button" className="mb-2 rounded border bg-white px-3 py-2 text-indigo-800"
        onClick={() => revise({ ...review, matches: { ...review.matches, ...Object.fromEntries(suggestions) } })}>
        Preview {suggestions.length} one-to-one matches
      </button>}
      <div className="max-h-72 divide-y divide-amber-200 overflow-auto">
        {rows.map((r) => <div key={r.line} className="space-y-1 py-2">
          <p>Line {r.line} · {r.date.slice(0, 10)} · {r.description} · <strong>{r.amount} {r.symbol ?? account?.currency}</strong></p>
          {!r.conflict && (r.candidates?.length || r.status === 'review' || review.matches?.[r.line]) ?
            <select aria-label={`Handle line ${r.line}`} className="w-full rounded border bg-white p-2"
              value={r.match ?? review.matches?.[r.line] ?? 0}
              onChange={(e) => revise({ ...review, matches: { ...review.matches, [r.line]: Number(e.target.value) } })}>
              <MatchOptions candidates={r.candidates} distinct />
            </select> : null}
          {r.early && !r.match && <label className="block"><input type="checkbox" checked={!!review.not_covered?.includes(r.line)}
            onChange={(e) => revise({ ...review, not_covered: include(review.not_covered, r.line, e.target.checked) })} /> This entry was missing from the opening. Let it change later balances.</label>}
          {r.error && <p className="text-amber-900">{r.error}</p>}
        </div>)}
      </div>
    </div>}
    {closing && !opening && <label className="block"><input type="checkbox" checked={!!review.derive}
      onChange={(e) => revise({ ...review, derive: e.target.checked })} /> Use the dated closing balance to check the opening</label>}
    {(opening || review.derive) && <label className="block"><input type="checkbox" checked={!!review.complete}
      onChange={(e) => revise({ ...review, complete: e.target.checked })} /> I verified the entire period, including cutoff dates, with no missing or unresolved activity.</label>}
    <OpeningEffects changes={result.changes} account={account} review={review} revise={revise} />
  </fieldset>
}

export function OpeningEffects({ changes, account, review, revise }: { changes?: OpeningChange[] } & Partial<Pick<Props, 'account' | 'review' | 'revise'>>) {
  return changes?.map((v) => <section key={v.asset_id} className="w-full space-y-2 rounded-lg border border-slate-200 bg-slate-50 p-3 text-sm tabular-nums">
    <h3 className="font-semibold">Opening · {account?.primary_quote_asset_id === v.asset_id ? account.currency : account?.positions?.find((p) => p.asset_id === v.asset_id)?.symbol ?? `Asset #${v.asset_id}`}</h3>
    <p>{v.day.slice(0, 10)} · {v.before} → {v.start.slice(0, 10)} · {v.after}</p>
    <p>{v.proof ?? `Already included before ${v.anchor.slice(0, 10)}. Missing months remain unverified.`}</p>
    {v.blocked && <p className="font-semibold text-amber-900">Preview only. No opening or adjustment will change. {v.blocked}.</p>}
    {v.adjustments?.map((a) => <div key={a.id}>
      <p>{a.day.slice(0, 10)} · Adjustment #{a.id} · {a.before} → {a.after}{a.after === '0' && ' (withdrawn)'}</p>
      <p className="text-xs">{a.reason}</p>
      {review && revise && a.reason !== 'Unchanged' && <select aria-label={`Adjustment #${a.id}`} className="mt-1 w-full rounded border bg-white p-2"
        value={review.related?.includes(a.id) ? 'related' : review.independent?.includes(a.id) ? 'independent' : ''}
        onChange={(e) => revise({ ...review, related: include(review.related, a.id, e.target.value === 'related'), independent: include(review.independent, a.id, e.target.value === 'independent') })}>
        <option value="">Unverified · defer this group</option>
        {a.observation_id && <option value="related">The statement proves this covered the same difference</option>}
        <option value="independent">Separate reason · keep the adjustment</option>
      </select>}
    </div>)}
    <ul className="max-h-44 divide-y overflow-auto text-xs">
      {v.effects?.map((p) => <li key={p.id} className="py-1">{p.day.slice(0, 10)} · Reported {p.reported} · Ledger {p.before} → {p.after} · Gap {p.before_difference} → {p.difference}{p.original && ` · Previously confirmed: ${p.original}`}</li>)}
    </ul>
    <p className="font-medium">Current ledger {v.current} → {v.proposed}</p>
  </section>)
}
