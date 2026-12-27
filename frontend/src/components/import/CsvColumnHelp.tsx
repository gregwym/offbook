import type { GlobalAISettings, GlobalAIUseCase } from '../../types/aiSettings'

// CsvColumnHelp says, before the Preview click, what happens if local column
// detection fails: the headings and first two data rows go to the configured
// Statement extraction target for a mapping suggestion. The Preview click is
// the consent for this file; Map columns locally keeps it on the device.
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
        <p className="font-medium">Preview reads this CSV on this device.</p>
        <p>
          {settings
            ? 'AI column help isn’t connected, so if the columns can’t be detected you’ll choose them yourself from the first two rows.'
            : 'AI column help isn’t available right now. If the columns can’t be detected you’ll choose them yourself from the first two rows.'}
        </p>
      </section>
    )
  }
  const connection = target.connection_name || 'the configured connection'
  const model = target.model || 'Model default'
  return (
    <section aria-label="Column help when columns aren’t recognised" className="note note-info space-y-1.5">
      <p className="font-medium">Preview reads this CSV on this device first.</p>
      <p>
        If the columns can’t be detected, the column headings and first 2 data rows go to{' '}
        <span className="font-medium">{connection}</span> · {model} ({target.host}) to suggest the mapping. No other
        rows, account name or login is sent.
      </p>
      <p>
        Clicking Preview is your consent for this file. Nothing is posted to your ledger. To keep the file on this
        device, use Map columns locally.
      </p>
    </section>
  )
}
