import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'
import { buildCategoryTree, flattenCategoryTree, type TreeCategory } from '../lib/categoryTree'

export type PickerCategory = TreeCategory
// Extra entries listed above the categories, such as "Keep Dining" or a new
// category that is created only when the changes are applied.
export type PickerExtra = { value: string, label: string, display?: string }

type Item = { value: string, label: string, depth: number }

// CategoryPicker picks one category from a nested, searchable list (#954).
// The list opens in place under the button, so it works the same at 390px.
// `onNew` adds a "+ New category" entry at the end; the caller decides
// whether that creates the category now or stages it.
export function CategoryPicker({ label, value, placeholder, categories, extras = [], disabled, onChange, onNew, pathSeparator = ' / ', showFullPath = false, compact = false }: {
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
      .map(n => ({ value: String(n.category.id), label: q || showFullPath ? n.path : n.category.name, depth: q || showFullPath ? 0 : n.depth })),
  ]
  const entries = onNew ? items.length + 1 : items.length
  const matchedExtra = extras.find(e => e.value === value)
  const shown = matchedExtra ? (matchedExtra.display ?? matchedExtra.label)
    : nodes.find(n => String(n.category.id) === value)?.path ?? placeholder

  useEffect(() => {
    if (!open) return
    const away = (e: MouseEvent) => { if (!root.current?.contains(e.target as Node)) setOpen(false) }
    document.addEventListener('mousedown', away)
    return () => document.removeEventListener('mousedown', away)
  }, [open])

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
  return <div ref={root} className="min-w-0 w-full max-w-full">
    <button ref={button} type="button" aria-label={label} aria-haspopup="listbox" aria-expanded={open} disabled={disabled}
      title={shown} onClick={() => open ? setOpen(false) : show()}
      className={'flex w-full min-w-0 max-w-full items-center justify-between gap-2 rounded-lg border border-gray-300 bg-surface text-left text-gray-900 disabled:bg-gray-50 disabled:text-gray-500 ' +
        (compact ? 'min-h-9 px-2 py-1 text-sm' : 'min-h-11 px-3 text-base')}>
      <span className="min-w-0 flex-1 truncate">{shown}</span>
      <span aria-hidden="true" className="text-gray-500">▾</span>
    </button>
    {open && <div className="mt-1 w-full min-w-0 max-w-full overflow-hidden rounded-lg border border-gray-300 bg-surface shadow-lg" onKeyDown={key}>
      <input autoFocus type="search" value={query} placeholder="Search categories" aria-label="Search categories"
        role="combobox" aria-expanded="true" aria-controls={id} aria-activedescendant={entries ? option(Math.min(active, entries - 1)) : undefined}
        onChange={e => { setQuery(e.target.value); setActive(0) }}
        className={'w-full min-w-0 rounded-t-lg border-b border-gray-200 px-3 outline-none ' + (compact ? 'min-h-9 text-sm' : 'min-h-11 text-base')} />
      <ul id={id} role="listbox" aria-label={label} className="max-h-72 w-full max-w-full overflow-x-hidden overflow-y-auto overscroll-contain py-1">
        {items.map((item, i) => <li key={item.value} id={option(i)} role="option" aria-selected={item.value === value}
          onMouseDown={e => e.preventDefault()} onClick={() => choose(i)} onMouseMove={() => setActive(i)}
          className={'flex min-w-0 cursor-pointer items-center break-words wrap-anywhere px-3 ' + (compact ? 'min-h-9 text-sm ' : 'min-h-10 ') + (item.depth ? 'pl-8 ' : '') +
            (i === active ? 'bg-indigo-50 ' : '') + (item.value === value ? 'font-semibold text-indigo-700' : 'text-gray-900')}>
          {item.label}
        </li>)}
        {!items.length && <li className="px-3 py-2 text-gray-500">No matching categories</li>}
        {onNew && <li id={option(items.length)} role="option" aria-selected={false}
          onMouseDown={e => e.preventDefault()} onClick={() => choose(items.length)} onMouseMove={() => setActive(items.length)}
          className={'flex min-h-10 min-w-0 cursor-pointer items-center border-t border-gray-200 px-3 font-medium text-indigo-700 break-words wrap-anywhere ' + (active === items.length ? 'bg-indigo-50' : '')}>
          + New category
        </li>}
      </ul>
    </div>}
  </div>
}
