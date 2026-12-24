// LoadFailed stands where a list would be when it could not be read, so an
// outage never looks like an empty book.
export function LoadFailed({ what, retry }: { what: string; retry: () => void }) {
  return (
    <div className="note note-warn mt-4 flex flex-wrap items-center justify-between gap-3" role="alert">
      <span>Couldn’t load {what}.</span>
      <button type="button" onClick={retry} className="btn btn-sm">Retry</button>
    </div>
  )
}
