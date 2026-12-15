import type { PatternGroup, PatternOption, ReviewInbox } from '../types/categorizationRule'
import { addDecimal } from '../lib/decimal'
import { field, number, total, transactions, groupBy, type Assignment, type CategoryDraft, type Proposal } from '../lib/organization'
import { AmountDisplay } from './AmountDisplay'

function Totals({ groups }: { groups: PatternGroup[] }) {
  return <div className="flex flex-wrap gap-x-3 font-medium tabular-nums">
    <span>{transactions(total(groups))}</span>
    {groupBy(groups, g => g.symbol).map(([symbol, rows]) =>
      <AmountDisplay key={symbol} amount={rows.reduce((sum, g) => addDecimal(sum, g.amount), '0')} currency={symbol} />)}
  </div>
}

export function CategoryEditor({ proposal, options, onChange }: {
  proposal: Proposal, options: PatternOption[], onChange: (draft: CategoryDraft) => void
}) {
  const { groups, draft } = proposal
  const title = groups[0].to
  return <fieldset className="min-w-0 space-y-3 rounded-xl border border-gray-200 p-4">
    <legend className="sr-only">{title}</legend>
    <h3 className="text-base font-semibold">{title}<span className="ml-2 rounded bg-indigo-50 px-2 py-1 text-xs text-indigo-700">New</span></h3>
    <div>
      <p className="text-gray-600">{[...new Set(groups.map(g => g.merchant))].join(' · ')}</p>
      <Totals groups={groups} />
    </div>
    {[...new Set(groups.map(g => g.reason))].map(reason => <p key={reason} className="text-gray-600">{reason}</p>)}
    <div className="flex gap-1.5">
      {(['create', 'existing', 'decline'] as const).map(mode => <button type="button" key={mode}
        className="min-h-11 flex-1 rounded-lg border border-gray-300 px-1 text-xs font-semibold aria-pressed:border-indigo-500 aria-pressed:bg-indigo-50 aria-pressed:text-indigo-700"
        aria-pressed={draft.mode === mode} onClick={() => onChange({ ...draft, mode })}>
        {{ create: 'Create', existing: 'Use existing', decline: 'Decline' }[mode]}
      </button>)}
    </div>
    {draft.mode === 'create' && <>
      <label className="block space-y-1"><span>Category name</span>
        <input className={field} value={draft.name} onChange={e => onChange({ ...draft, name: e.target.value })} /></label>
      <label className="block space-y-1"><span>Parent category</span>
        <select className={field} value={draft.parent ?? ''} onChange={e => onChange({ ...draft, parent: Number(e.target.value) || undefined })}>
          <option value="">Top level</option>
          {options.filter(o => o.can_parent).map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
        </select></label>
    </>}
    {draft.mode === 'existing' && <label className="block space-y-1"><span>Existing category</span>
      <select className={field} value={draft.existing ?? ''} onChange={e => onChange({ ...draft, existing: Number(e.target.value) || undefined })}>
        <option value="">Choose a category…</option>
        {options.map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
      </select></label>}
    {draft.mode === 'decline' && <p>These transactions stay unchanged unless you choose another category.</p>}
  </fieldset>
}

export function ReviewScope({ inbox, onTransfers }: { inbox: ReviewInbox, onTransfers?: () => void }) {
  const parts = [
    ['Review here', inbox.here],
    ['In possible transfer pairs', inbox.possible_transfers],
    ['Transfer category without a match', inbox.unpaired],
    ['Already paired', inbox.paired],
    ['Pending', inbox.pending],
    ['Investment activity', inbox.investments],
    ['Other, including manual, split or skipped', inbox.other],
  ] as const
  return <section className="space-y-2 rounded-xl border border-gray-200 p-4">
    <h4 className="font-semibold">Needs review · {number(inbox.total)}</h4>
    <p>{number(inbox.total - inbox.uncategorized)} categorized · {number(inbox.uncategorized)} uncategorized</p>
    <dl className="border-t border-gray-200 pt-2">
      {parts.filter(([, count]) => count > 0).map(([label, count]) =>
        <div key={label} className="flex justify-between gap-3 py-0.5">
          <dt>{label}</dt><dd className="font-medium tabular-nums">{number(count)}</dd>
        </div>)}
    </dl>
    <p className="text-xs text-gray-600">Each transaction counts once, across all dates and accounts. Suggestions can also cover reviewed history.</p>
    {inbox.unpaired > 0 && <p className="text-xs">Check unmatched transfers in Needs review with the Transfer category. That filter also includes possible pairs.</p>}
    {inbox.possible_transfers > 0 && onTransfers && <button type="button" className="min-h-11 font-medium text-indigo-700"
      onClick={onTransfers}>Review possible transfers</button>}
  </section>
}

type SelectionProps = { groups: Assignment[], inbox?: ReviewInbox }

export function Selection({ groups, inbox }: SelectionProps) {
  const changed = total(groups.filter(g => g.changes_category))
  const reviewed = total(groups.filter(g => !g.changes_category && (!g.review || g.reviewOnly) && !g.changes_tags && g.marks_reviewed))
  const tags = total(groups.filter(g => g.changes_tags))
  const manual = total(groups.filter(g => g.review && !g.reviewOnly))
  const sourceOnly = total(groups.filter(g => !g.review && !g.changes_category && !g.changes_tags && !g.marks_reviewed))
  return <div role="status" className="space-y-1 rounded-xl bg-indigo-50 p-4 text-indigo-950">
    <p className="text-base font-semibold">{transactions(total(groups))} selected</p>
    <p>Category changes · {number(changed)}</p>
    <p>Marked reviewed only · {number(reviewed)}</p>
    {inbox && <p>Still needs review after applying · {number(inbox.total - total(groups.filter(g => g.marks_reviewed)))}</p>}
    {tags > 0 && <p>Automatic tag changes · {number(tags)}</p>}
    {sourceOnly > 0 && <p>Category source only · {number(sourceOnly)}</p>}
    {manual > 0 && <p>Saved as your category choices · {number(manual)}</p>}
  </div>
}

export function Impact({ groups, inbox }: SelectionProps) {
  const categories = [...new Set(groups.filter(g => g.creation).map(g => g.to))]
  const moves = groupBy(groups.filter(g => g.changes_category),
    g => JSON.stringify([g.from, g.to, g.budget_from, g.budget_to]))
  return <>
    <Selection groups={groups} inbox={inbox} />
    {groupBy(groups.filter(g => g.reviewOnly), g => g.from).map(([category, kept]) =>
      <p key={category}>Keep {category} · {transactions(total(kept))} reviewed without changing category or tags</p>)}
    <h3 className="font-semibold">New categories · {categories.length}</h3>
    {categories.map(name => <p key={name}>{name}</p>)}
    <h3 className="font-semibold">Report and budget impact</h3>
    <p className="text-gray-600">{moves.length ? 'Totals cover all selected dates, by currency.' : 'No category totals move.'}</p>
    {moves.map(([key, rows]) => {
      const g = rows[0]
      return <div key={key} className="space-y-1 border-t border-gray-200 pt-3">
        <p>{g.from} → {g.to}</p>
        <Totals groups={rows} />
        <p className="text-gray-600">Budget · {g.budget_from === g.budget_to ? g.budget_from + ' unchanged' : g.budget_from + ' → ' + g.budget_to}</p>
      </div>
    })}
  </>
}
