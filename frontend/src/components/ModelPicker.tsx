import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { ChevronDown, RefreshCw } from 'lucide-react'

// ModelPicker browses the model IDs a connection returned, or accepts a typed
// custom ID (#970). The current value and the search text are separate, so an
// already saved model is shown as-is and opening the list never filters by it.
// Closing or canceling leaves the current value untouched. The list opens in
// place so it also works on narrow touch screens.
export function ModelPicker({ label, value, models, hint, onChange, onRetry, disabled = false }: {
  label: string
  value: string
  // undefined: loading, null: request failed, []: connection returned none.
  models: string[] | null | undefined
  hint?: ReactNode
  onChange: (value: string) => void
  onRetry?: () => void
  disabled?: boolean
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const root = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const id = useId()
  const inputId = `${id}-input`
  const listId = `${id}-list`
  const hintId = `${id}-hint`
  const option = (index: number) => `${id}-option-${index}`
  const loading = models === undefined
  const failed = models === null
  const empty = Array.isArray(models) && models.length === 0
  const q = query.trim().toLowerCase()
  const items = (models ?? []).filter((model) => !q || model.toLowerCase().includes(q))
  const stateText = loading
    ? 'Loading models…'
    : failed
      ? 'Model list unavailable.'
      : empty
        ? 'No models returned by this connection.'
        : items.length === 0
          ? 'No matching models'
          : null

  useEffect(() => {
    if (!open) return
    const away = (e: MouseEvent) => {
      if (!root.current?.contains(e.target as Node)) {
        setOpen(false)
        setQuery('')
      }
    }
    document.addEventListener('mousedown', away)
    return () => document.removeEventListener('mousedown', away)
  }, [open])

  function show() {
    setQuery('')
    setActive(Math.max(0, (models ?? []).findIndex((model) => model === value)))
    setOpen(true)
  }

  function close(restoreFocus = false) {
    setOpen(false)
    setQuery('')
    if (restoreFocus) trigger.current?.focus()
  }

  function choose(model: string) {
    close()
    onChange(model)
    trigger.current?.focus()
  }

  function searchKey(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      if (!items.length) return
      setActive((n) => (n + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length)
    } else if (e.key === 'Home' && items.length) {
      e.preventDefault()
      setActive(0)
    } else if (e.key === 'End' && items.length) {
      e.preventDefault()
      setActive(items.length - 1)
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (items.length) choose(items[Math.min(active, items.length - 1)])
    }
  }

  function rootKey(e: KeyboardEvent<HTMLDivElement>) {
    if (e.key === 'Escape' && open) {
      e.preventDefault()
      e.stopPropagation()
      close(true)
    }
  }

  function inputKey(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'ArrowDown' && !open && !disabled) {
      e.preventDefault()
      show()
    }
  }

  return (
    <div ref={root} className="block text-sm" onKeyDown={rootKey}>
      <label htmlFor={inputId} className="block">
        <span className="mb-1 block font-medium text-gray-700">{label}</span>
      </label>
      <div className="flex items-stretch gap-1.5">
        <input
          id={inputId}
          type="text"
          className="block min-h-11 w-full min-w-0 flex-1 rounded-md border border-gray-300 px-3 py-2 text-base focus:border-indigo-500 focus:outline-none sm:text-sm"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={inputKey}
          placeholder="Model default"
          autoComplete="off"
          spellCheck={false}
          disabled={disabled}
          aria-describedby={hint ? hintId : undefined}
        />
        <button
          ref={trigger}
          type="button"
          aria-label="Browse models"
          aria-haspopup="listbox"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          disabled={disabled}
          onClick={() => (open ? close() : show())}
          className="inline-flex min-h-11 shrink-0 items-center gap-1 rounded-md border border-gray-300 bg-surface px-2.5 text-sm text-gray-700 hover:bg-gray-50 disabled:bg-gray-50 disabled:text-gray-500"
        >
          <ChevronDown size={14} aria-hidden="true" /> Browse
        </button>
      </div>
      {open && (
        <div className="mt-1 rounded-lg border border-gray-300 bg-surface shadow-lg">
          <input
            autoFocus
            type="search"
            value={query}
            placeholder="Search models"
            aria-label="Search models"
            role="combobox"
            aria-expanded="true"
            aria-controls={listId}
            aria-activedescendant={items.length ? option(Math.min(active, items.length - 1)) : undefined}
            aria-autocomplete="list"
            onChange={(e) => { setQuery(e.target.value); setActive(0) }}
            onKeyDown={searchKey}
            className="min-h-11 w-full min-w-0 rounded-t-lg border-b border-gray-200 px-3 text-base outline-none"
          />
          <ul id={listId} role="listbox" aria-label="Models" className="max-h-72 overflow-y-auto overscroll-contain py-1">
            {items.map((model, i) => (
              <li
                key={`${model}-${i}`}
                id={option(i)}
                role="option"
                aria-selected={model === value}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => choose(model)}
                onMouseMove={() => setActive(i)}
                className={'flex min-h-11 cursor-pointer items-center break-all px-3 text-sm ' +
                  (i === active ? 'bg-indigo-50 ' : '') +
                  (model === value ? 'font-semibold text-indigo-700' : 'text-gray-900')}
              >
                {model}
              </li>
            ))}
            {stateText && <li className="px-3 py-2 text-gray-500">{stateText}</li>}
          </ul>
        </div>
      )}
      {hint && <p id={hintId} className="mt-1 text-xs text-gray-500">{hint}</p>}
      {(failed || empty) && onRetry && (
        <button
          type="button"
          onClick={onRetry}
          className="mt-1 inline-flex items-center gap-1 rounded border border-indigo-300 bg-surface px-2 py-1 text-xs font-medium text-indigo-700 hover:bg-indigo-50"
        >
          <RefreshCw size={12} aria-hidden="true" /> Retry loading models
        </button>
      )}
    </div>
  )
}
