import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'

// CsvColumnHelp says, before the Preview click, what happens if local column
// detection fails: Offbook reads the uploaded file on its server, and if the
// columns aren't recognised, the headings and first two redacted data rows go
// to the configured Statement extraction target for a mapping suggestion. The
// Preview click is the consent for this file; Map columns locally skips AI.
export function CsvColumnHelp({ target, settings, loading }: {
  target?: GlobalAIUseCase
  settings: GlobalAISettings | null
  loading: boolean
}) {
  if (loading) {
    return (
      <section aria-label="Column help" className="note note-info">
        <p>Checking whether AI column help is available for this CSV…</p>
      </section>
    )
  }
  if (!target) {
    return (
      <section aria-label="Column help" className="note note-info space-y-1">
        <p className="font-medium">Preview reads this CSV on the Offbook server.</p>
        <p>
          {settings
            ? 'AI column help isn’t connected, so the file isn’t sent to any AI service. If the columns can’t be detected you’ll choose them yourself from the first two rows.'
            : 'AI column help isn’t available right now. If the columns can’t be detected you’ll choose them yourself from the first two rows.'}
        </p>
      </section>
    )
  }
  const connection = target.connection_name || 'the configured connection'
  const model = target.model || 'Model default'
  return (
    <section aria-label="Column help when columns aren’t recognised" className="note note-info space-y-1.5">
      <p className="font-medium">Preview reads this CSV on the Offbook server first.</p>
      <p>
        If the columns can’t be detected, the column headings and first 2 data rows go to{' '}
        <span className="font-medium">{connection}</span> · {model} ({target.host}) to suggest the mapping. Account
        numbers, card numbers, contact details and other identifying values are removed before sending. No other rows,
        account name or login is sent.
      </p>
      <p>
        Clicking Preview is your consent for this file. Nothing is posted to your ledger. To keep the file from going
        to AI, use Map columns locally.
      </p>
    </section>
  )
}
