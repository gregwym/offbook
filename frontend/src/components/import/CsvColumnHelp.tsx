import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'

// CsvColumnHelp gives the short destination/scope notice before the Preview
// click. Preview is the one consent for this file: local analysis runs first,
// and only if needed the configured Statement extraction target reads the
// headings and redacted transaction details (columns and trades), never a PDF
// notice or a promise limited to the first two rows.
export function CsvColumnHelp({ target, settings, loading }: {
  target?: GlobalAIUseCase
  settings: GlobalAISettings | null
  loading: boolean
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
      <section aria-label="Column help" className="note note-info space-y-1">
        <p className="font-medium">Preview reads this CSV on the Offbook server.</p>
        <p className="text-xs">
          {settings
            ? 'AI help isn’t connected, so the file isn’t sent to any AI service. If columns or activities can’t be detected, you’ll choose them yourself in the preview without AI.'
            : 'AI help isn’t available right now. If columns or activities can’t be detected, you’ll choose them yourself in the preview without AI.'}
        </p>
      </section>
    )
  }
  const connection = target.connection_name || 'the configured connection'
  const model = target.model || 'Model default'
  return (
    <section aria-label="Column help when columns aren’t recognised" className="note note-info space-y-1.5">
      <p className="font-medium">
        If needed, Preview sends headers and redacted transaction details to{' '}
        <span>{connection}</span> · {model} ({target.host}) to identify columns and trades.
      </p>
      <p className="text-xs">
        Account numbers, card numbers, contact details and other identifying values are removed before sending.
        Clicking Preview is your consent for this file; nothing is posted to your ledger. Use Map columns locally to
        keep the file from going to AI.
      </p>
    </section>
  )
}
