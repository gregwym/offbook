import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { ChevronDown } from 'lucide-react'
import { CategoryIcon } from './CategoryIcon'
import { Floating } from './Floating'
import { buildCategoryTree, flattenCategoryTree, type TreeCategory } from '../lib/categoryTree'

export type PickerCategory = TreeCategory & { icon?: string | null, color?: string | null }
// Extra entries listed above the categories, such as "Keep Dining" or a new
// category that is created only when the changes are applied.
export type PickerExtra = { value: string, label: string, display?: string }

type Item = { value: string, label: string, depth: number, category?: PickerCategory }

// CategoryPicker picks one category from a nested, searchable list (#954).
// The list floats under the button.
// `onNew` adds a "+ New category" entry at the end; the caller decides
// whether that creates the category now or stages it.
export function CategoryPicker({ label, value, placeholder, categories, extras = [], excludeID, disabled, onChange, onNew, pathSeparator = ' / ', showFullPath = false, compact = false, look = 'field' }: {
  label: string
  value: string
  // Shown when `value` matches nothing in the list.
  placeholder: string
  categories: PickerCategory[]
  extras?: PickerExtra[]
  // Leaves this category out of the list after the tree is built, so its
  // children keep their parent path and nesting.
  excludeID?: number | null
  disabled?: boolean
  onChange: (value: string) => void
  // Gets the search text, so the new category can start with that name.
  onNew?: (name: string) => void
  // Organize Review renders "Parent › Child" everywhere.
  pathSeparator?: string
  showFullPath?: boolean
  // The Review table uses a smaller control without changing other pickers.
  compact?: boolean
  // `row` is a category in a list: its readable name, without a field frame.
  // The row's left strip carries the color.
  look?: 'field' | 'row'
}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const search = useRef<HTMLInputElement>(null)
  const id = useId()
  const nodes = flattenCategoryTree(buildCategoryTree(categories, pathSeparator))
    .filter(n => excludeID == null || n.category.id !== excludeID)
  const q = query.trim().toLowerCase()
  const items: Item[] = [
    ...extras.filter(e => !q || e.label.toLowerCase().includes(q)).map(e => ({ ...e, depth: 0 })),
    ...nodes.filter(n => !q || n.path.toLowerCase().includes(q))
      .map(n => ({ category: n.category, value: String(n.category.id), label: q || showFullPath ? n.path : n.category.name, depth: q || showFullPath ? 0 : n.depth })),
  ]
  const entries = onNew ? items.length + 1 : items.length
  const matchedExtra = extras.find(e => e.value === value)
  const current = matchedExtra ? undefined : nodes.find(n => String(n.category.id) === value)
  const shown = matchedExtra ? (matchedExtra.display ?? matchedExtra.label) : current?.path ?? placeholder
  const row = look === 'row'

  // Focused once the panel has its place, so the page doesn't scroll to it.
  useLayoutEffect(() => { if (anchor) search.current?.focus({ preventScroll: true }) }, [anchor])

  function show(button: HTMLButtonElement) {
    setQuery('')
    setActive(Math.max(0, items.findIndex(i => i.value === value)))
    setAnchor(button)
  }

  function close() {
    setAnchor(null)
    anchor?.focus()
  }

  function choose(index: number) {
    close()
    if (index === items.length) onNew?.(query.trim())
    else onChange(items[index].value)
  }

  function key(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.stopPropagation()
      close()
    } else if (e.key === 'Tab') {
      close() // The next stop is the one after the button.
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      setActive(n => (n + (e.key === 'ArrowDown' ? 1 : entries - 1)) % Math.max(1, entries))
    } else if (e.key === 'Enter' && entries) {
      e.preventDefault()
      choose(Math.min(active, entries - 1))
    }
  }

  const option = (index: number) => id + '-' + index
  return <div className="min-w-0 w-full max-w-full">
    <button type="button" aria-label={label} aria-haspopup="listbox" aria-expanded={anchor != null} disabled={disabled}
      title={shown} onClick={(e) => anchor ? setAnchor(null) : show(e.currentTarget)}
      className={'group min-w-0 max-w-full items-center gap-2 text-left disabled:text-sub ' +
        (row ? 'inline-flex min-h-8 rounded-md px-1 -ml-1 text-body hover:bg-muted pointer-coarse:min-h-9'
          : 'flex w-full rounded-md border border-stroke bg-surface text-ink hover:border-accent/45 disabled:bg-muted ' + (compact ? 'min-h-9 px-2.5 py-1 text-[0.8125rem]' : 'min-h-10.75 px-3 text-base md:text-sm'))}>
      {row ? <span className="min-w-0 truncate">{current?.category.name ?? shown}</span>
        : <>
          {current && <CategoryIcon category={current.category} size={compact ? 18 : 24} />}
          <span className="min-w-0 flex-1 truncate">{shown}</span>
        </>}
      <ChevronDown size={15} aria-hidden="true" className={'shrink-0 text-soft ' + (row ? 'opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100 pointer-coarse:opacity-100' : '')} />
    </button>
    {anchor && <Floating anchor={anchor} matchWidth onAway={() => setAnchor(null)} onKeyDown={key} className="flex flex-col overflow-hidden">
      <input ref={search} type="search" value={query} placeholder="Search categories" aria-label="Search categories"
        role="combobox" aria-expanded="true" aria-controls={id} aria-activedescendant={entries ? option(Math.min(active, entries - 1)) : undefined}
        onChange={e => { setQuery(e.target.value); setActive(0) }}
        className={'w-full min-w-0 shrink-0 border-b border-line bg-surface px-3 text-ink outline-none ' + (compact ? 'min-h-9 text-sm' : 'min-h-11 text-base md:text-sm')} />
      <ul id={id} role="listbox" aria-label={label} className="max-h-72 min-h-0 w-full overflow-x-hidden overflow-y-auto overscroll-contain py-1">
        {items.map((item, i) => <li key={item.value} id={option(i)} role="option" aria-selected={item.value === value}
          onMouseDown={e => e.preventDefault()} onClick={() => choose(i)} onMouseMove={() => setActive(i)}
          className={'flex min-w-0 cursor-pointer items-center gap-2.5 wrap-anywhere px-3 text-sm ' + (compact ? 'min-h-9 ' : 'min-h-10 ') + (item.depth ? 'pl-8 ' : '') +
            (i === active ? 'bg-tint ' : '') + (item.value === value ? 'font-semibold text-accent' : 'text-ink')}>
          {item.category && <CategoryIcon category={item.category} size={compact ? 20 : 26} />}
          {item.label}
        </li>)}
        {!items.length && <li className="px-3 py-2 text-sub">No matching categories</li>}
        {onNew && <li id={option(items.length)} role="option" aria-selected={false}
          onMouseDown={e => e.preventDefault()} onClick={() => choose(items.length)} onMouseMove={() => setActive(items.length)}
          className={'flex min-h-10 min-w-0 cursor-pointer items-center border-t border-line px-3 text-sm font-medium text-accent ' + (active === items.length ? 'bg-tint' : '')}>
          + New category
        </li>}
      </ul>
    </Floating>}
  </div>
}
