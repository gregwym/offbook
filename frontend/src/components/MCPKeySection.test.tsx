import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it } from 'vitest'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { MCPKeySection } from './MCPKeySection'

const route = '/api/v1/me/mcp-keys'
type Key = { id: number; name: string; scopes: string[] | null; created_at: string | null; last_used_at: string | null }

// A small stand-in for the API, holding the keys this user has.
function serveKeys(keys: Key[]) {
  const sent: unknown[] = []
  const updated: unknown[] = []
  let next = 10
  server.use(
    http.get(route, () => HttpResponse.json({ data: keys, total: keys.length })),
    http.post(route, async ({ request }) => {
      const body = await request.json() as { name: string; full_access?: boolean; scopes?: string[] }
      sent.push(body)
      next++
      const scopes = body.full_access ? null : (body.scopes ?? [])
      const key = { id: next, name: body.name.trim() || `Assistant ${next - 10}`, scopes, created_at: '2026-12-27T10:00:00Z', last_used_at: null }
      keys.push(key)
      return HttpResponse.json({ data: { ...key, key: `sample-${next}` } }, { status: 201 })
    }),
    http.patch(`${route}/:id`, async ({ params, request }) => {
      const body = await request.json() as { full_access?: boolean; scopes?: string[] }
      updated.push({ id: Number(params.id), ...body })
      const key = keys.find((k) => k.id === Number(params.id))
      if (!key) return HttpResponse.json({ error: 'This key no longer exists.', code: 'MCP_KEY_NOT_FOUND' }, { status: 404 })
      key.scopes = body.full_access ? null : (body.scopes ?? [])
      return HttpResponse.json({ data: key })
    }),
    http.delete(`${route}/:id`, ({ params }) => {
      const at = keys.findIndex((k) => k.id === Number(params.id))
      if (at < 0) return HttpResponse.json({ error: 'This key no longer exists.', code: 'MCP_KEY_NOT_FOUND' }, { status: 404 })
      keys.splice(at, 1)
      return new HttpResponse(null, { status: 204 })
    }),
  )
  return { sent, updated }
}

const row = (at: number) => within(screen.getAllByRole('listitem')[at])

it('defaults to limited with only Mine Totals checked, and hides Household outside a household', async () => {
  serveKeys([])
  renderPage(<MCPKeySection />)
  expect(await screen.findByText('No keys yet.')).toBeInTheDocument()
  expect(screen.getByRole('radio', { name: 'Limited' })).toBeChecked()
  expect(screen.getByRole('radio', { name: 'Full access' })).not.toBeChecked()
  expect(screen.getByRole('checkbox', { name: 'Totals Mine' })).toBeChecked()
  expect(screen.getByRole('checkbox', { name: 'Budgets Mine' })).not.toBeChecked()
  expect(screen.queryByRole('checkbox', { name: 'Totals Household' })).not.toBeInTheDocument()
  expect(screen.queryByText('Household')).not.toBeInTheDocument()
})

it('creates named and unnamed keys with scopes and shows each secret only once', async () => {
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
  // The next key starts from the same safe default.
  expect(screen.getByRole('checkbox', { name: 'Totals Mine' })).toBeChecked()

  fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
  await waitFor(() => expect(screen.getByLabelText('New key')).toHaveValue('sample-12'))
  expect(api.sent).toEqual([
    { name: 'Assistant A', full_access: false, scopes: ['personal:totals'] },
    { name: '', full_access: false, scopes: ['personal:totals'] },
  ])
  expect(screen.getAllByRole('listitem')).toHaveLength(2)
  expect(row(0).getByText('Mine: Totals')).toBeInTheDocument()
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

it('creates Mine Totals + Household Budgets with labeled checkboxes and unavailable cells', async () => {
  resetStores()
  useScopeStore.setState({ available: ['personal', 'household'], householdId: 10 })
  const api = serveKeys([])
  renderPage(<MCPKeySection />)
  await screen.findByText('No keys yet.')

  expect(screen.getByRole('columnheader', { name: 'Mine' })).toBeInTheDocument()
  expect(screen.getByRole('columnheader', { name: 'Household' })).toBeInTheDocument()
  expect(screen.getByRole('checkbox', { name: 'Totals Household' })).not.toBeChecked()
  // Transactions and Source records have no Household checkbox.
  expect(screen.queryByRole('checkbox', { name: 'Transactions Household' })).not.toBeInTheDocument()
  expect(screen.queryByRole('checkbox', { name: 'Source records Household' })).not.toBeInTheDocument()
  expect(screen.getByLabelText('Transactions Household not available')).toBeInTheDocument()
  expect(screen.getByLabelText('Source records Household not available')).toBeInTheDocument()

  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'PA' } })
  fireEvent.click(screen.getByRole('checkbox', { name: 'Budgets Household' }))
  fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
  await screen.findByLabelText('New key')
  expect(api.sent).toEqual([
    { name: 'PA', full_access: false, scopes: ['personal:totals', 'household:budgets'] },
  ])
  expect(row(0).getByText('Mine: Totals · Household: Budgets')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))

  // Full access sends full_access:true and hides the grid.
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Debug' } })
  fireEvent.click(screen.getByRole('radio', { name: 'Full access' }))
  expect(screen.queryByRole('checkbox', { name: 'Totals Mine' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
  await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(2))
  expect(api.sent[1]).toEqual({ name: 'Debug', full_access: true })
  expect(row(1).getByText('Full access')).toBeInTheDocument()
})

it('says what is unknown and full access for a key from before the upgrade', async () => {
  serveKeys([
    { id: 1, name: 'Existing key', scopes: null, created_at: null, last_used_at: null },
    { id: 2, name: 'Used since', scopes: [], created_at: null, last_used_at: '2026-12-27T10:00:00Z' },
  ])
  renderPage(<MCPKeySection />)
  expect(await screen.findByText('Created: unknown · Last used: unknown')).toBeInTheDocument()
  expect(row(0).getByText('Full access')).toBeInTheDocument()
  expect(row(1).getByText('Full access')).toBeInTheDocument()
  expect(row(1).getByText(/Created: unknown · Last used .*2026/)).toBeInTheDocument()
})

it('lists scope summaries and edits a key in place with Save and Cancel', async () => {
  resetStores()
  useScopeStore.setState({ available: ['personal', 'household'], householdId: 10 })
  const keys: Key[] = [
    { id: 1, name: 'Assistant', scopes: null, created_at: '2026-12-27T10:00:00Z', last_used_at: null },
    { id: 2, name: 'PA', scopes: ['personal:totals', 'household:budgets'], created_at: '2026-12-27T10:00:00Z', last_used_at: null },
  ]
  const api = serveKeys(keys)
  renderPage(<MCPKeySection />)
  await screen.findByText('Assistant')
  expect(row(0).getByText('Full access')).toBeInTheDocument()
  expect(row(1).getByText('Mine: Totals · Household: Budgets')).toBeInTheDocument()

  fireEvent.click(screen.getByRole('button', { name: 'Edit Assistant' }))
  expect(screen.getByRole('radio', { name: 'Full access' })).toBeChecked()
  fireEvent.click(screen.getByRole('radio', { name: 'Limited' }))
  expect(screen.getByRole('checkbox', { name: 'Totals Mine' })).toBeChecked()
  fireEvent.click(screen.getByRole('checkbox', { name: 'Budgets Mine' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(api.updated).toEqual([
    { id: 1, full_access: false, scopes: ['personal:totals', 'personal:budgets'] },
  ]))
  expect(screen.getByText('Mine: Totals, Budgets')).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()

  // Cancel discards a change.
  fireEvent.click(screen.getByRole('button', { name: 'Edit PA' }))
  fireEvent.click(screen.getByRole('checkbox', { name: 'Transactions Mine' }))
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(api.updated).toHaveLength(1)
  expect(row(1).getByText('Mine: Totals · Household: Budgets')).toBeInTheDocument()
})

it('revokes the chosen key by its identity, not its name', async () => {
  const keys: Key[] = [
    { id: 1, name: 'Same', scopes: null, created_at: null, last_used_at: null },
    { id: 2, name: 'Same', scopes: null, created_at: null, last_used_at: null },
  ]
  serveKeys(keys)
  renderPage(<MCPKeySection />)
  await screen.findByRole('list')
  fireEvent.click(row(1).getByRole('button', { name: 'Revoke Same' }))
  await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(1))
  expect(keys.map((k) => k.id)).toEqual([1])
})

it('keeps a new key on screen while another key is revoked', async () => {
  serveKeys([{ id: 1, name: 'Old', scopes: null, created_at: null, last_used_at: null }])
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
  const keys: Key[] = [
    { id: 1, name: 'Gone', scopes: null, created_at: null, last_used_at: null },
    { id: 2, name: 'Kept', scopes: null, created_at: null, last_used_at: null },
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

it('lets only an administrator turn a key into a Debug key', async () => {
  resetStores()
  const api = serveKeys([{ id: 1, name: 'Kazari', scopes: null, created_at: null, last_used_at: null }])
  const admin = renderPage(<MCPKeySection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit Kazari' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Debug' }))
  expect(screen.getByText(/including other people’s accounts/)).toBeInTheDocument()
  expect(screen.queryByRole('checkbox', { name: 'Totals Mine' })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByRole('button', { name: 'Edit Kazari' })
  expect(row(0).getByText('Debug')).toBeInTheDocument()
  expect(api.updated).toEqual([{ id: 1, full_access: false, scopes: ['debug'] }])
  fireEvent.click(screen.getByRole('button', { name: 'Edit Kazari' }))
  expect(screen.getByRole('radio', { name: 'Debug' })).toBeChecked()
  admin.unmount()

  serveKeys([])
  useAuthStore.setState({ user: { id: 2, is_admin: false } })
  renderPage(<MCPKeySection />)
  await screen.findByText('No keys yet.')
  expect(screen.queryByRole('radio', { name: 'Debug' })).not.toBeInTheDocument()
})
