import { type FormEvent, useId, useState } from 'react'
import { Check, Merge, Palette, Tag } from 'lucide-react'
import { CATEGORY_COLOR_PALETTE, defaultCategoryColor, safeCategoryColor } from '../../lib/categoryColor'
import { categoryErr } from '../../lib/categoryErr'
import { CATEGORY_ICON_OPTIONS } from '../../lib/categoryIcons'
import type { Category } from '../../types/category'
import { ActionRow } from '../ActionRow'
import { CategoryIcon } from '../CategoryIcon'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { ModalShell } from '../ModalShell'
import { DeleteCategoryDialog } from './DeleteCategoryDialog'

// Reports read these, so they keep their place in the list.
const roleSlugs = new Set([
  'income', 'transfer', 'reconciliation', 'investments', 'investment-buys', 'investment-sells', 'stock-splits',
  'interest', 'dividends', 'rewards',
])

type CategoryPatch = { name?: string; parent_id?: number | null; icon?: string | null; color?: string | null }

const iconLabel = (id: string) => CATEGORY_ICON_OPTIONS.find((option) => option.id === id)?.label ?? 'Tag'

// CategoryDrawer renames, moves and restyles a category, and leads to deleting it.
export function CategoryDrawer({ category, groups, paths, replacements, onUpdate, onDelete, onClose }: {
  category: Category
  groups: Category[]
  paths: Map<number, string>
  replacements: Category[]
  onUpdate: (patch: CategoryPatch) => Promise<void>
  onDelete: (replaceWith: number | 'none') => Promise<void>
  onClose: () => void
}) {
  const [name, setName] = useState(category.name)
  const [parentID, setParentID] = useState(category.parent_id != null ? String(category.parent_id) : '')
  const originalIcon = category.icon ?? ''
  const originalColor = (safeCategoryColor(category.color) ?? defaultCategoryColor(category.id)).toUpperCase()
  const [icon, setIcon] = useState(originalIcon)
  const [color, setColor] = useState(originalColor)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const roleProtected = roleSlugs.has(category.slug)
  const iconLabelID = useId()
  const colorLabelID = useId()
  const preview = { ...category, icon: icon || null, color }

  const pickIcon = (next: string) => {
    setIcon(next)
    setError(null)
  }
  const pickColor = (next: string) => {
    setColor(next.toUpperCase())
    setError(null)
  }

  const save = async (e: FormEvent) => {
    e.preventDefault()
    const patch: CategoryPatch = {}
    if (name.trim() !== category.name) {
      if (!name.trim()) {
        setError('Enter a name for the category.')
        return
      }
      patch.name = name.trim()
    }
    const parent = parentID ? Number(parentID) : null
    if (parent !== (category.parent_id ?? null)) patch.parent_id = parent
    if (icon !== originalIcon) patch.icon = icon || null
    if (color !== originalColor) patch.color = color
    if (Object.keys(patch).length === 0) {
      onClose()
      return
    }
    setSaving(true)
    setError(null)
    try {
      await onUpdate(patch)
      onClose()
    } catch (err) {
      setError(categoryErr(err, name.trim()))
      setSaving(false)
    }
  }

  return (
    <>
      <ModalShell
        title={<span className="flex items-center gap-3"><span data-appearance-preview className="inline-flex"><CategoryIcon category={preview} size={42} /></span><span className="min-w-0">{category.name}</span></span>}
        aria-label={`Edit ${category.name}`}
        onClose={onClose}
        closeDisabled={saving}
      >
        <form className="contents" onSubmit={(e) => void save(e)}>
          <div className="sheet-body space-y-4">
            <Field label="Name">
              <input value={name} maxLength={60} onChange={(e) => { setName(e.target.value); setError(null) }} className={inputClass} />
            </Field>

            <div role="group" aria-labelledby={iconLabelID} className="min-w-0">
              <div className="mb-1.5 flex items-baseline justify-between gap-2">
                <span id={iconLabelID} className="field-label">Icon</span>
                <span className="text-xs text-sub">Selected: {iconLabel(icon)}</span>
              </div>
              <div className="grid grid-cols-6 gap-1.5">
                {CATEGORY_ICON_OPTIONS.map((option) => {
                  const selected = icon === option.id
                  return (
                    <button
                      key={option.id}
                      type="button"
                      aria-label={option.label}
                      aria-pressed={selected}
                      title={option.label}
                      onClick={() => pickIcon(option.id)}
                      className={`grid min-h-11 min-w-11 place-items-center rounded-[0.625rem] border transition-colors ${selected ? 'border-accent bg-tint text-accent' : 'border-line bg-surface text-body hover:bg-canvas hover:text-ink'}`}
                    >
                      <option.Icon size={20} strokeWidth={1.8} aria-hidden="true" />
                    </button>
                  )
                })}
                <button
                  type="button"
                  aria-label="Tag"
                  aria-pressed={icon === ''}
                  title="Tag (default)"
                  onClick={() => pickIcon('')}
                  className={`grid min-h-11 min-w-11 place-items-center rounded-[0.625rem] border transition-colors ${icon === '' ? 'border-accent bg-tint text-accent' : 'border-line bg-surface text-body hover:bg-canvas hover:text-ink'}`}
                >
                  <Tag size={20} strokeWidth={1.8} aria-hidden="true" />
                </button>
              </div>
            </div>

            <div role="group" aria-labelledby={colorLabelID} className="min-w-0">
              <div className="mb-1.5 flex items-baseline justify-between gap-2">
                <span id={colorLabelID} className="field-label">Color</span>
                <span className="font-mono text-xs text-sub">Selected: {color}</span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {CATEGORY_COLOR_PALETTE.map((option) => {
                  const selected = color === option.hex
                  return (
                    <button
                      key={option.hex}
                      type="button"
                      aria-label={option.name}
                      aria-pressed={selected}
                      title={`${option.name} ${option.hex}`}
                      onClick={() => pickColor(option.hex)}
                      style={{ backgroundColor: option.hex }}
                      className={`grid size-9 place-items-center rounded-full border-2 transition-[box-shadow,border-color] ${selected ? 'border-ink ring-2 ring-accent ring-offset-2 ring-offset-surface' : 'border-line hover:border-accent/60'}`}
                    >
                      {selected && <Check size={16} strokeWidth={3} aria-hidden="true" className="text-white drop-shadow-[0_1px_2px_rgba(0,0,0,0.55)]" />}
                    </button>
                  )
                })}
              </div>
              <label className="mt-2.5 flex min-h-11 items-center gap-2.5 rounded-[0.625rem] border border-line bg-canvas px-3 text-sm text-body">
                <Palette size={17} aria-hidden="true" className="shrink-0 text-sub" />
                <span className="min-w-0 flex-1">Custom color</span>
                <input
                  type="color"
                  aria-label="Custom color"
                  value={color.toLowerCase()}
                  onChange={(e) => pickColor(e.target.value)}
                  className="h-8 w-12 shrink-0 cursor-pointer rounded-md border border-stroke bg-transparent p-0.5"
                />
              </label>
            </div>

            {roleProtected ? (
              <p className="note">Reports depend on this category. You can rename it, but not delete or move it.</p>
            ) : (
              <>
                <Field label="Group under">
                  <select value={parentID} onChange={(e) => { setParentID(e.target.value); setError(null) }} className={inputClass}>
                    <option value="">None</option>
                    {groups.filter((g) => g.id !== category.id).map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
                  </select>
                </Field>
                <ActionRow
                  icon={Merge}
                  title="Delete or merge"
                  sub="Move what uses it to another category"
                  label={`Delete or merge ${category.name}`}
                  onClick={() => setDeleting(true)}
                />
              </>
            )}
            {error && <p role="alert" className="note note-error">{error}</p>}
          </div>
          <div className="sheet-foot">
            <button type="button" onClick={onClose} disabled={saving} className="btn">Cancel</button>
            <button type="submit" disabled={saving} className="btn btn-primary">{saving ? 'Saving…' : 'Save'}</button>
          </div>
        </form>
      </ModalShell>
      {deleting && (
        <DeleteCategoryDialog
          category={category}
          paths={paths}
          replacements={replacements}
          onDelete={async (replaceWith) => { await onDelete(replaceWith); onClose() }}
          onClose={() => setDeleting(false)}
        />
      )}
    </>
  )
}
