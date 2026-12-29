import { acceptanceAPIURL } from './env.mjs'

// importCSV imports a file as the dialog does, without AI: upload, wait for the
// preview, import. It returns the result.
export async function importCSV(cookie, accountID, fileName, body) {
  const call = async (path, init) => {
    const res = await fetch(`${acceptanceAPIURL()}${path}`, { ...init, headers: { cookie, ...init?.headers } })
    if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
    return (await res.json()).data
  }
  const form = new FormData()
  form.append('file', new Blob([body], { type: 'text/csv' }), fileName)
  form.append('consent', 'false')
  let job = await call(`/imports?account_id=${accountID}`, { method: 'POST', body: form })
  for (let i = 0; job.status === 'processing' && i < 100; i++) {
    await new Promise((resolve) => setTimeout(resolve, 100))
    job = await call(`/imports/${job.id}`)
  }
  if (!job.preview) throw new Error(`${fileName} has no preview: ${job.status} ${job.error_message ?? ''}`)
  return call(`/imports/${job.id}/commit`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ version: job.preview.version }),
  })
}

// readAgain answers the note about a file that was imported already.
export async function readAgain(page) {
  await page.locator('summary', { hasText: 'Read it again' }).click()
  await page.getByRole('button', { name: 'Read again' }).click()
}
