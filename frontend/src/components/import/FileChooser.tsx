import { useEffect, useRef } from 'react'

// FileChooser is the browser's own file box, kept to the file the form has. It
// also shows a file that was handed over from an earlier try, and it reports
// the same file when that is chosen again.
export function FileChooser({ file, disabled, describedBy, onChoose }: {
  file: File | null
  disabled: boolean
  describedBy?: string
  onChoose: (file: File | null) => void
}) {
  const ref = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const input = ref.current
    if (!input) return
    const showFile = () => {
      if (!file) {
        input.value = ''
      } else if (input.files?.[0] !== file && typeof DataTransfer === 'function') {
        const held = new DataTransfer()
        held.items.add(file)
        input.files = held.files
      }
    }
    showFile()
    // The click emptied the box, and the owner then chose nothing.
    input.addEventListener('cancel', showFile)
    return () => input.removeEventListener('cancel', showFile)
  }, [file])

  return (
    <input
      ref={ref}
      type="file"
      aria-describedby={describedBy}
      disabled={disabled}
      accept=".csv,text/csv,application/pdf,image/png,image/jpeg,image/gif,image/webp"
      className="block w-full cursor-pointer rounded-xl border border-dashed border-stroke bg-canvas px-4 py-5 text-sm text-body file:mr-3 file:rounded-md file:border-0 file:bg-tint file:px-3 file:py-2 file:font-semibold file:text-accent hover:border-accent disabled:cursor-default disabled:opacity-50 disabled:hover:border-stroke"
      // The browser reports a choice only when the box changes.
      onClick={(e) => { e.currentTarget.value = '' }}
      onChange={(e) => onChoose(e.target.files?.[0] ?? null)}
    />
  )
}
