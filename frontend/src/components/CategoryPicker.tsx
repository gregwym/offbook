import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'
import { ChevronDown } from 'lucide-react'
import { CategoryIcon } from './CategoryIcon'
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
export function CategoryPicker({ label, value, placeholder, categories, extras = [], disabled, onChange, onNew, pathSeparator = ' / ', showFullPath = false, compact = false, look = 'field' }: {
  label: string
  value: string
  // Shown when `value` matches nothing in the list.
  placeholder: string
  categories: PickerCategory[]
  extras?: PickerExtra[]
  disabled?: boolean
  onChange: (value: string) => void
  // Gets the search text, so the new category can start with that name.
  onNew?: (name: string) => void
  // Organize Review renders "Parent › Child" everywhere.
  pathSeparator?: string
  showFullPath?: boolean
  // The Review table uses a smaller control without changing other pickers.
  compact?: boolean
  // `row` is a category in a list: its color and name, without a frame.
  look?: 'field' | 'row'
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const root = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const id = useId()
  const nodes = flattenCategoryTree(buildCategoryTree(categories, pathSeparator))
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

  useEffect(() => {
    if (!open) return
    const away = (e: MouseEvent) => { if (!root.current?.contains(e.target as Node)) setOpen(false) }
    document.addEventListener('mousedown', away)
    return () => document.removeEventListener('mousedown', away)
  }, [open])

  const list = useRef<HTMLDivElement>(null)
  useEffect(() => { if (open) list.current?.scrollIntoView?.({ block: 'nearest' }) }, [open])

  function show() {
    setQuery('')
    setActive(Math.max(0, items.findIndex(i => i.value === value)))
    setOpen(true)
  }

  function choose(index: number) {
    setOpen(false)
    button.current?.focus()
    if (index === items.length) onNew?.(query.trim())
    else onChange(items[index].value)
  }

  function key(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.stopPropagation()
      setOpen(false)
      button.current?.focus()
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      setActive(n => (n + (e.key === 'ArrowDown' ? 1 : entries - 1)) % Math.max(1, entries))
    } else if (e.key === 'Enter' && entries) {
      e.preventDefault()
      choose(Math.min(active, entries - 1))
    }
  }

  const option = (index: number) => id + '-' + index
  return <div ref={root} className="relative min-w-0 w-full max-w-full">
    <button ref={button} type="button" aria-label={label} aria-haspopup="listbox" aria-expanded={open} disabled={disabled}
      title={shown} onClick={() => open ? setOpen(false) : show()}
      className={'group flex w-full min-w-0 max-w-full items-center gap-2 text-left disabled:text-sub ' +
        (row ? 'min-h-8 rounded-md px-2 -ml-2 text-body hover:bg-muted pointer-coarse:min-h-9'
          : 'rounded-md border border-stroke bg-surface text-ink hover:border-accent/45 disabled:bg-muted ' + (compact ? 'min-h-9 px-2.5 py-1 text-[0.8125rem]' : 'min-h-10.75 px-3 text-base md:text-sm'))}>
      {row ? <span className="dot" style={{ background: current?.category.color || undefined }} />
        : !compact && current && <CategoryIcon category={current.category} size={24} />}
      <span className={'min-w-0 truncate ' + (row ? '' : 'flex-1')}>{row ? current?.category.name ?? shown : shown}</span>
      <ChevronDown size={15} aria-hidden="true" className={'shrink-0 text-soft ' + (row ? 'opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100 pointer-coarse:opacity-100' : '')} />
    </button>
    {open && <div ref={list} onKeyDown={key}
      className="absolute left-0 top-full z-40 mt-1 w-full min-w-64 scroll-mb-24 overflow-hidden rounded-lg border border-line bg-surface shadow-float">
      <input autoFocus type="search" value={query} placeholder="Search categories" aria-label="Search categories"
        role="combobox" aria-expanded="true" aria-controls={id} aria-activedescendant={entries ? option(Math.min(active, entries - 1)) : undefined}
        onChange={e => { setQuery(e.target.value); setActive(0) }}
        className={'w-full min-w-0 border-b border-line bg-surface px-3 text-ink outline-none ' + (compact ? 'min-h-9 text-sm' : 'min-h-11 text-base md:text-sm')} />
      <ul id={id} role="listbox" aria-label={label} className="max-h-72 w-full max-w-full overflow-x-hidden overflow-y-auto overscroll-contain py-1">
        {items.map((item, i) => <li key={item.value} id={option(i)} role="option" aria-selected={item.value === value}
          onMouseDown={e => e.preventDefault()} onClick={() => choose(i)} onMouseMove={() => setActive(i)}
          className={'flex min-w-0 cursor-pointer items-center gap-2.5 wrap-anywhere px-3 text-sm ' + (compact ? 'min-h-9 ' : 'min-h-10 ') + (item.depth ? 'pl-8 ' : '') +
            (i === active ? 'bg-tint ' : '') + (item.value === value ? 'font-semibold text-accent' : 'text-ink')}>
          {item.category && !compact && <CategoryIcon category={item.category} size={26} />}
          {item.label}
        </li>)}
        {!items.length && <li className="px-3 py-2 text-sub">No matching categories</li>}
        {onNew && <li id={option(items.length)} role="option" aria-selected={false}
          onMouseDown={e => e.preventDefault()} onClick={() => choose(items.length)} onMouseMove={() => setActive(items.length)}
          className={'flex min-h-10 min-w-0 cursor-pointer items-center border-t border-line px-3 text-sm font-medium text-accent ' + (active === items.length ? 'bg-tint' : '')}>
          + New category
        </li>}
      </ul>
    </div>}
  </div>
}
