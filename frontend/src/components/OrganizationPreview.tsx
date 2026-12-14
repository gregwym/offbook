import type { PatternGroup, PatternOption } from '../types/categorizationRule'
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

export function Selection({ groups }: { groups: Assignment[] }) {
  const changed = total(groups.filter(g => g.changes_category))
  const reviewed = total(groups.filter(g => !g.changes_category && !g.review && !g.changes_tags && g.marks_reviewed))
  const tags = total(groups.filter(g => g.changes_tags))
  const manual = total(groups.filter(g => g.review))
  const sourceOnly = total(groups.filter(g => !g.review && !g.changes_category && !g.changes_tags && !g.marks_reviewed))
  return <div role="status" className="space-y-1 rounded-xl bg-indigo-50 p-4 text-indigo-950">
    <p className="text-base font-semibold">{transactions(total(groups))} selected</p>
    <p>Category changes · {number(changed)}</p>
    <p>Marked reviewed only · {number(reviewed)}</p>
    {tags > 0 && <p>Automatic tag changes · {number(tags)}</p>}
    {sourceOnly > 0 && <p>Category source only · {number(sourceOnly)}</p>}
    {manual > 0 && <p>Saved as your category choices · {number(manual)}</p>}
  </div>
}

export function Impact({ groups }: { groups: Assignment[] }) {
  const categories = [...new Set(groups.filter(g => g.creation).map(g => g.to))]
  const moves = groupBy(groups.filter(g => g.changes_category),
    g => JSON.stringify([g.from, g.to, g.budget_from, g.budget_to]))
  return <>
    <Selection groups={groups} />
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
