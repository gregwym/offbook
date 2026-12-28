import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage } from '../test/testUtils'
import { MCPKeySection } from './MCPKeySection'

const route = '/api/v1/me/mcp-keys'
type Key = { id: number; name: string; created_at: string | null; last_used_at: string | null }

// A small stand-in for the API, holding the keys this user has.
function serveKeys(keys: Key[]) {
  const sent: unknown[] = []
  let next = 10
  server.use(
    http.get(route, () => HttpResponse.json({ data: keys, total: keys.length })),
    http.post(route, async ({ request }) => {
      const body = await request.json() as { name: string }
      sent.push(body)
      next++
      const key = { id: next, name: body.name.trim() || `Assistant ${next - 10}`, created_at: '2026-12-27T10:00:00Z', last_used_at: null }
      keys.push(key)
      return HttpResponse.json({ data: { ...key, key: `sample-${next}` } }, { status: 201 })
    }),
    http.delete(`${route}/:id`, ({ params }) => {
      const at = keys.findIndex((k) => k.id === Number(params.id))
      if (at < 0) return HttpResponse.json({ error: 'This key no longer exists.', code: 'MCP_KEY_NOT_FOUND' }, { status: 404 })
      keys.splice(at, 1)
      return new HttpResponse(null, { status: 204 })
    }),
  )
  return { sent }
}

const row = (at: number) => within(screen.getAllByRole('listitem')[at])

it('creates named and unnamed keys and shows each value only once', async () => {
  const api = serveKeys([])
  const first = renderPage(<MCPKeySection />)
  expect(await screen.findByText('No keys yet.')).toBeInTheDocument()

  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Assistant A' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
  const key = await screen.findByLabelText('New key')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveValue('sample-11')
  fireEvent.click(screen.getByRole('button', { name: 'Show key' }))
  expect(key).toHaveAttribute('type', 'text')
  expect(screen.getByText(/\/api\/v1\/mcp$/)).toBeInTheDocument()
  expect(screen.getByText('Authorization: Bearer <key>')).toBeInTheDocument()
  expect(screen.getByLabelText('Name')).toHaveValue('')

  fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
  await waitFor(() => expect(screen.getByLabelText('New key')).toHaveValue('sample-12'))
  expect(api.sent).toEqual([{ name: 'Assistant A' }, { name: '' }])
  expect(screen.getAllByRole('listitem')).toHaveLength(2)
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(screen.queryByLabelText('New key')).not.toBeInTheDocument()
  first.unmount()

  renderPage(<MCPKeySection />)
  expect(await screen.findByText('Assistant A')).toBeInTheDocument()
  expect(row(1).getByText('Assistant 2')).toBeInTheDocument()
  expect(row(0).getByText('MCP')).toBeInTheDocument()
  expect(row(0).getByText(/Created .*2026.* · Never used/)).toBeInTheDocument()
  expect(screen.queryByLabelText('New key')).not.toBeInTheDocument()
  expect(screen.queryByDisplayValue(/sample-/)).not.toBeInTheDocument()
})

it('says what is unknown about a key from before the upgrade', async () => {
  serveKeys([
    { id: 1, name: 'Existing key', created_at: null, last_used_at: null },
    { id: 2, name: 'Used since', created_at: null, last_used_at: '2026-12-27T10:00:00Z' },
  ])
  renderPage(<MCPKeySection />)
  expect(await screen.findByText('Created: unknown · Last used: unknown')).toBeInTheDocument()
  expect(row(1).getByText(/Created: unknown · Last used .*2026/)).toBeInTheDocument()
})

it('revokes the chosen key by its identity, not its name', async () => {
  const keys = [
    { id: 1, name: 'Same', created_at: null, last_used_at: null },
    { id: 2, name: 'Same', created_at: null, last_used_at: null },
  ]
  serveKeys(keys)
  renderPage(<MCPKeySection />)
  await screen.findByRole('list')
  fireEvent.click(row(1).getByRole('button', { name: 'Revoke Same' }))
  await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(1))
  expect(keys.map((k) => k.id)).toEqual([1])
})

it('keeps a new key on screen while another key is revoked', async () => {
  serveKeys([{ id: 1, name: 'Old', created_at: null, last_used_at: null }])
  renderPage(<MCPKeySection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create key' }))
  await screen.findByLabelText('New key')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke Old' }))
  await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(1))
  expect(screen.getByLabelText('New key')).toHaveValue('sample-11')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke Assistant 1' }))
  expect(await screen.findByText('No keys yet.')).toBeInTheDocument()
  expect(screen.queryByLabelText('New key')).not.toBeInTheDocument()
})

it('reads the keys again after revoking one that another page already revoked', async () => {
  const keys = [
    { id: 1, name: 'Gone', created_at: null, last_used_at: null },
    { id: 2, name: 'Kept', created_at: null, last_used_at: null },
  ]
  serveKeys(keys)
  renderPage(<MCPKeySection />)
  await screen.findByText('Gone')
  keys.splice(0, 1)
  fireEvent.click(screen.getByRole('button', { name: 'Revoke Gone' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not confirm the change')
  expect(screen.queryByRole('list')).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
  expect(await screen.findByText('Kept')).toBeInTheDocument()
  expect(screen.queryByText('Gone')).not.toBeInTheDocument()
})

it('checks again after a create that could not be confirmed', async () => {
  serveKeys([])
  server.use(http.post(route, () => new HttpResponse(null, { status: 500 })))
  renderPage(<MCPKeySection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create key' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not confirm the change')
  fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
  expect(await screen.findByText('No keys yet.')).toBeInTheDocument()
})
