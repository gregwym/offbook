// copyField copies what a text field holds. Browsers offer the Clipboard API
// on https and localhost only; at a plain http address the older command works.
export async function copyField(field: HTMLInputElement): Promise<boolean> {
  field.focus()
  field.select()
  try {
    await navigator.clipboard.writeText(field.value)
    return true
  } catch {
    return document.execCommand('copy')
  }
}
