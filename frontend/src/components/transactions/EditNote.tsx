// EditNote says what an edit did besides the change itself, next to where it
// was made. A dialog covers the page's Toast.
export type EditNoteProps = { message: string; busy: boolean; onUndo?: () => void }

export function EditNote({ message, busy, onUndo }: EditNoteProps) {
  return (
    <p role="status" className="note flex items-center gap-3">
      <span className="flex-1">{message}</span>
      {onUndo && <button type="button" disabled={busy} onClick={onUndo} className="btn btn-sm btn-ghost text-accent">Undo</button>}
    </p>
  )
}
