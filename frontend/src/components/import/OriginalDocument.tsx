// OriginalDocument opens the owner's own copy next to the preview. The file is
// read in this browser only.
export function OriginalDocument({ source, url, error, onChoose }: {
  source: string
  url: string | null
  error: string | null
  onChoose: (file: File | null) => Promise<void>
}) {
  return (
    <section aria-label="Original document" className="card px-3 py-2 text-xs text-body">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium text-ink">Original document for checking:</span>
        {url ? (
          <a
            href={url + (source === 'pdf' ? '#page=1' : '')}
            target="_blank"
            rel="noreferrer"
            className="btn btn-sm btn-tint"
          >
            Open original {source === 'pdf' ? 'page 1' : 'photo'}
          </a>
        ) : (
          <label className="btn btn-sm cursor-pointer has-focus-visible:outline-3 has-focus-visible:outline-accent/60">
            Choose local original to view (not sent)
            <input
              type="file"
              className="sr-only"
              accept="application/pdf,image/png,image/jpeg,image/gif,image/webp"
              onChange={(e) => void onChoose(e.target.files?.[0] ?? null)}
            />
          </label>
        )}
      </div>
      {error && <p role="alert" className="mt-1 text-loss">{error}</p>}
      {!url && <p className="mt-1 text-sub">Choosing the file opens it here. It is not uploaded.</p>}
    </section>
  )
}
