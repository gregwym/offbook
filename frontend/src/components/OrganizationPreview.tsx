import type { PatternGroup, PatternOption } from '../types/categorizationRule'
import { clean, effectiveCount, effectiveTotals, field, firstSentence, number, transactions, groupBy, type Assignment, type CategoryDraft, type Proposal } from '../lib/organization'
import { AmountDisplay } from './AmountDisplay'
import { CategoryPicker } from './CategoryPicker'

function Totals({ groups, excluded }: { groups: PatternGroup[], excluded?: Set<number> }) {
  const excludedSet = excluded ?? new Set<number>()
  const count = groups.reduce((n, g) => n + effectiveCount(g, excludedSet), 0)
  const totals = effectiveTotals(groups, excludedSet)
  return <div className="flex flex-wrap gap-x-3 font-medium tabular-nums">
    <span>{transactions(count)}</span>
    {totals.map(total => <AmountDisplay key={total.currency} amount={total.amount} currency={total.currency} />)}
  </div>
}

export function CategoryEditor({ proposal, options, onChange }: {
  proposal: Proposal, options: PatternOption[], onChange: (draft: CategoryDraft) => void
}) {
  const { groups, draft } = proposal
  const title = groups[0].to
  const reason = groups.map(g => g.reason?.trim()).find(Boolean) ?? ''
  const involved = groups.map(g => `${g.merchant} (${number(g.count)})`).join(' · ')
  // The first reason is enough once; the involved merchants carry the counts.
  return <fieldset className="min-w-0 space-y-3 rounded-xl border border-gray-200 p-4">
    <legend className="sr-only">{title}</legend>
    <h3 className="text-base font-semibold">{title}<span className="ml-2 rounded bg-indigo-50 px-2 py-1 text-xs text-indigo-700">New</span></h3>
    <div>
      <Totals groups={groups} />
    </div>
    {reason && <p className="text-gray-600" title={reason}>{firstSentence(reason)}</p>}
    {involved && <p className="text-gray-600">{involved}</p>}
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
        <select className={field} value={draft.newParent !== undefined ? '__new__' : (draft.parent ?? '')}
          onChange={e => {
            if (e.target.value === '__new__') onChange({ ...draft, parent: undefined, newParent: draft.newParent ?? '' })
            else onChange({ ...draft, parent: Number(e.target.value) || undefined, newParent: undefined })
          }}>
          <option value="">Top level</option>
          {options.filter(o => o.can_parent).map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
          <option value="__new__">{draft.newParent ? 'New top-level: ' + (clean(draft.newParent) || 'category') : 'New top-level category…'}</option>
        </select></label>
      {draft.newParent !== undefined && <label className="block space-y-1"><span>New parent category</span>
        <input className={field} maxLength={60} value={draft.newParent}
          onChange={e => onChange({ ...draft, newParent: e.target.value })} /></label>}
    </>}
    {draft.mode === 'existing' && <div className="space-y-1"><span>Existing category</span>
      <CategoryPicker label="Existing category" value={String(draft.existing ?? '')} placeholder="Choose a category…"
        categories={options} onChange={v => onChange({ ...draft, existing: Number(v) || undefined })} /></div>}
  </fieldset>
}

export function Impact({ groups, left, excluded }: { groups: Assignment[], left?: number, excluded?: Set<number> }) {
  const excludedSet = excluded ?? new Set<number>()
  const categories = [...new Set(groups.filter(g => g.creation).map(g => g.to))]
  const moves = groupBy(groups.filter(g => g.changes_category),
    g => JSON.stringify([g.from, g.to, g.budget_from, g.budget_to]))
  const kept = groups.filter(g => !g.changes_category).reduce((n, g) => n + effectiveCount(g, excludedSet), 0)
  const tags = groups.filter(g => g.changes_tags).reduce((n, g) => n + effectiveCount(g, excludedSet), 0)
  return <>
    {moves.map(([key, rows]) => {
      const g = rows[0]
      return <div key={key} className="space-y-1 border-b border-gray-200 pb-3">
        <p className="font-medium">{g.from} → {g.to}</p>
        <Totals groups={rows} excluded={excludedSet} />
        {g.budget_from !== g.budget_to && <p className="text-gray-600">Budget · {g.budget_from} → {g.budget_to}</p>}
      </div>
    })}
    {kept > 0 && <p>{transactions(kept)} keep {kept === 1 ? 'its' : 'their'} category</p>}
    {categories.length > 0 && <p>New {categories.length === 1 ? 'category' : 'categories'} · {categories.join(', ')}</p>}
    {tags > 0 && <p>Tags change on {transactions(tags)}</p>}
    {left !== undefined && <p>{left ? transactions(left) + (left === 1 ? ' still needs' : ' still need') + ' review' : 'Nothing left to review'}</p>}
  </>
}
