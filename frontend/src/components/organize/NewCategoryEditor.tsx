import { clean, draftTarget, field, number, type CategoryDraft, type Proposal } from '../../lib/organize'
import type { OrganizeOption } from '../../types/organize'
import { CategoryPicker } from '../CategoryPicker'
import { Totals } from './Impact'

const modes = { create: 'Create', existing: 'Use existing', decline: 'Decline' } as const

// NewCategoryEditor confirms, renames or replaces one suggested category.
export function NewCategoryEditor({ proposal, options, onChange }: {
  proposal: Proposal
  options: OrganizeOption[]
  onChange: (draft: CategoryDraft) => void
}) {
  const { key, title, groups, draft } = proposal
  const reason = groups.map(g => g.reason).find(Boolean)
  const known = draft.mode === 'create' && draftTarget(key, draft, options)?.kind === 'existing'
  return <fieldset className="min-w-0 space-y-3 rounded-xl border border-gray-200 p-4">
    <legend className="sr-only">{title}</legend>
    <h3 className="text-base font-semibold">{title}<span className="ml-2 rounded bg-indigo-50 px-2 py-1 text-xs text-indigo-700">New</span></h3>
    <Totals list={groups.flatMap(g => g.transactions)} />
    {reason && <p className="line-clamp-2 text-gray-600" title={reason}>{reason}</p>}
    <p className="text-gray-600">{groups.map(g => `${g.merchant} (${number(g.transactions.length)})`).join(' · ')}</p>
    <div className="flex gap-1.5">
      {(Object.keys(modes) as (keyof typeof modes)[]).map(mode => <button type="button" key={mode}
        className="min-h-11 flex-1 rounded-lg border border-gray-300 px-1 text-xs font-semibold aria-pressed:border-indigo-500 aria-pressed:bg-indigo-50 aria-pressed:text-indigo-700"
        aria-pressed={draft.mode === mode} onClick={() => onChange({ ...draft, mode })}>{modes[mode]}</button>)}
    </div>
    {draft.mode === 'create' && <>
      <label className="block space-y-1"><span>Category name</span>
        <input className={field} value={draft.name} onChange={e => onChange({ ...draft, name: e.target.value })} /></label>
      <label className="block space-y-1"><span>Parent category</span>
        <select className={field} value={draft.newParent !== undefined ? 'new' : draft.parent ?? ''}
          onChange={e => onChange(e.target.value === 'new' ? { ...draft, parent: undefined, newParent: '' }
            : { ...draft, parent: Number(e.target.value) || undefined, newParent: undefined })}>
          <option value="">Top level</option>
          {options.filter(o => o.can_parent).map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
          <option value="new">{draft.newParent ? 'New top-level: ' + clean(draft.newParent) : 'New top-level category…'}</option>
        </select></label>
      {draft.newParent !== undefined && <label className="block space-y-1"><span>New parent category</span>
        <input className={field} value={draft.newParent} onChange={e => onChange({ ...draft, newParent: e.target.value })} /></label>}
      {known && <p className="text-gray-600">This category already exists and will be used.</p>}
    </>}
    {draft.mode === 'existing' && <div className="space-y-1"><span>Existing category</span>
      <CategoryPicker label="Existing category" value={String(draft.existing ?? '')} placeholder="Choose a category…"
        categories={options} onChange={v => onChange({ ...draft, existing: Number(v) || undefined })} /></div>}
  </fieldset>
}
