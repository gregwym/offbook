import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'

// CsvColumnHelp gives the short destination/scope notice before the Preview
// click. Preview is the one consent for this file: local analysis runs first,
// and only if needed the configured Statement extraction target reads the
// headings and every line with a date, never a PDF notice or a promise limited
// to a few rows. The default view keeps
// one sentence; the model, host, redaction and consent notes fold open on
// demand so a narrow screen stays compact.
export function CsvColumnHelp({ target, settings, loading, localAction }: {
  target?: GlobalAIUseCase
  settings: GlobalAISettings | null
  loading: boolean
  localAction: string
}) {
  if (loading) {
    return (
      <section aria-label="Column help" className="note note-info">
        <p>Checking whether AI help is available for this CSV…</p>
      </section>
    )
  }
  if (!target) {
    return (
      <section aria-label="Column help" className="note note-info">
        <p>
          {settings
            ? 'AI help isn’t connected, so Preview only reads this CSV on the Offbook server without AI; you’ll choose any columns, activities or asset types it can’t detect yourself.'
            : 'AI help isn’t available right now, so Preview only reads this CSV on the Offbook server without AI; you’ll choose any columns, activities or asset types it can’t detect yourself.'}
        </p>
      </section>
    )
  }
  const connection = target.connection_name || 'the configured connection'
  const model = target.model || 'Model default'
  return (
    <section aria-label="Column help when columns aren’t recognised" className="note note-info space-y-1.5">
      <p className="font-medium">
        If needed, Preview sends the headers and every redacted line of this file to{' '}
        <span>{connection}</span> to identify columns, activities, asset types and renamed securities.
      </p>
      <details className="text-xs">
        <summary className="cursor-pointer select-none font-medium text-accent">Model, host and privacy notes</summary>
        <div className="mt-1 space-y-1">
          <p>Model: {model} · Host: {target.host}</p>
          <p>A line goes with all of its columns, because any of them can say what happened, such as a separate column with Buy or Sell.</p>
          <p>Columns with account numbers, card numbers or contact details are left out, and long numbers and email addresses in other columns are removed before sending.</p>
          <p>Clicking Preview is your consent for this file; nothing is posted to your ledger. Use {localAction} to keep the file from going to AI.</p>
        </div>
      </details>
    </section>
  )
}
