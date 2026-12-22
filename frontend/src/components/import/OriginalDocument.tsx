// OriginalDocument opens the owner's own copy next to the preview. The file is
// read in this browser only.
export function OriginalDocument({ source, url, error, onChoose }: {
  source: string
  url: string | null
  error: string | null
  onChoose: (file: File | null) => Promise<void>
}) {
  return (
    <section aria-label="Original document" className="rounded-md border border-gray-200 bg-surface px-3 py-2 text-xs text-gray-700">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium text-gray-800">Original document for checking:</span>
        {url ? (
          <a
            href={url + (source === 'pdf' ? '#page=1' : '')}
            target="_blank"
            rel="noreferrer"
            className="rounded border border-indigo-300 bg-indigo-50 px-2 py-0.5 font-medium text-indigo-700"
          >
            Open original {source === 'pdf' ? 'page 1' : 'photo'}
          </a>
        ) : (
          <label className="cursor-pointer rounded border border-gray-300 bg-gray-50 px-2 py-0.5 font-medium text-gray-700">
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
      {error && <p role="alert" className="mt-1 text-red-700">{error}</p>}
      {!url && <p className="mt-1 text-gray-500">Choosing the file opens it here. It is not uploaded.</p>}
    </section>
  )
}
