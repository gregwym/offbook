import { useEffect, useRef, useState } from 'react'

// FileChooser is the browser's own file box, kept to the files the form has. It
// also shows files handed over from an earlier try, accepts several files at
// once and accepts files dropped on it.
export function FileChooser({ files, disabled, describedBy, onChoose }: {
  files: File[]
  disabled: boolean
  describedBy?: string
  onChoose: (files: File[]) => void
}) {
  const ref = useRef<HTMLInputElement>(null)
  const [dragging, setDragging] = useState(false)

  useEffect(() => {
    const input = ref.current
    if (!input) return
    const showFiles = () => {
      if (files.length === 0) {
        input.value = ''
      } else if (typeof DataTransfer === 'function' &&
        (input.files?.length !== files.length || files.some((file, i) => input.files?.[i] !== file))) {
        const held = new DataTransfer()
        for (const file of files) held.items.add(file)
        input.files = held.files
      }
    }
    showFiles()
    // The click emptied the box, and the owner then chose nothing.
    input.addEventListener('cancel', showFiles)
    return () => input.removeEventListener('cancel', showFiles)
  }, [files])

  return (
    <div
      onDragEnter={(e) => { if (disabled) return; e.preventDefault(); setDragging(true) }}
      onDragOver={(e) => { if (disabled) return; e.preventDefault() }}
      onDragLeave={(e) => { if (e.currentTarget.contains(e.relatedTarget as Node | null)) return; setDragging(false) }}
      onDrop={(e) => {
        if (disabled) return
        e.preventDefault()
        setDragging(false)
        const dropped = Array.from(e.dataTransfer?.files ?? [])
        if (dropped.length) onChoose(dropped)
      }}
      className={dragging ? 'rounded-xl ring-2 ring-accent' : undefined}
    >
      <input
        ref={ref}
        type="file"
        multiple
        aria-describedby={describedBy}
        disabled={disabled}
        accept=".csv,text/csv,application/pdf,image/png,image/jpeg,image/gif,image/webp"
        className="block w-full cursor-pointer rounded-xl border border-dashed border-stroke bg-canvas px-4 py-5 text-sm text-body file:mr-3 file:rounded-md file:border-0 file:bg-tint file:px-3 file:py-2 file:font-semibold file:text-accent hover:border-accent disabled:cursor-default disabled:opacity-50 disabled:hover:border-stroke"
        // The browser reports a choice only when the box changes.
        onClick={(e) => { e.currentTarget.value = '' }}
        onChange={(e) => onChoose(Array.from(e.target.files ?? []))}
      />
    </div>
  )
}
