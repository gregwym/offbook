import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { MCPAccess, MCPKeySection, UserKeySection } from './MCPKeySection'

const route = '/api/v1/me/mcp-key'

beforeEach(resetStores)

it('creates a key for the selected book, hides it after dismissal, replaces it, and revokes it', async () => {
  setHouseholdScope(1)
  let scope = ''
  let issued = 0
  server.use(
    http.get(route, () => HttpResponse.json({ data: { scope } })),
    http.put(route, async ({ request }) => {
      const payload = await request.json()
      if (typeof payload !== 'object' || !payload || !('scope' in payload) || payload.scope !== 'household') {
        return new HttpResponse(null, { status: 400 })
      }
      scope = payload.scope
      issued += 1
      return HttpResponse.json({ data: { scope, key: `sample-${issued}` } })
    }),
    http.delete(route, () => { scope = ''; return new HttpResponse(null, { status: 204 }) }),
  )
  const first = renderPage(<MCPKeySection />)
  const select = await screen.findByRole('combobox', { name: 'Book for the new key' })
  fireEvent.change(select, { target: { value: 'household' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create read key' }))
  expect(await screen.findByText('Active read key: Household book.')).toBeInTheDocument()
  const key = screen.getByLabelText('New read key')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveValue('sample-1')
  fireEvent.click(screen.getByRole('button', { name: 'Show key' }))
  expect(key).toHaveAttribute('type', 'text')
  expect(screen.getByText(/\/api\/v1\/mcp$/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(screen.queryByLabelText('New read key')).not.toBeInTheDocument()
  first.unmount()
  renderPage(<MCPKeySection />)
  await screen.findByText('Active read key: Household book.')
  expect(screen.getByRole('heading', { name: 'MCP report access' })).toBeInTheDocument()
  expect(screen.getByText(/Streamable HTTP endpoint/)).toHaveTextContent('/api/v1/mcp')
  expect(screen.getByText('Authorization: Bearer <key>')).toBeInTheDocument()
  expect(screen.queryByLabelText('New read key')).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Replace read key' }))
  expect(await screen.findByLabelText('New read key')).toHaveValue('sample-2')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke read key' }))
  expect(await screen.findByText('No active read key.')).toBeInTheDocument()
  expect(screen.queryByLabelText('New read key')).not.toBeInTheDocument()
})

it('shows only the personal book without a household membership', async () => {
  renderPage(<MCPKeySection />)
  await screen.findByRole('combobox')
  expect(screen.getByRole('option', { name: 'Personal' })).toBeInTheDocument()
  expect(screen.queryByRole('option', { name: 'Household' })).not.toBeInTheDocument()
})

it('manages its own debug key and only shows the value on issuance', async () => {
  const debugRoute = '/api/v1/me/mcp-debug-key'
  let active = false
  let issued = 0
  server.use(
    http.get(debugRoute, () => HttpResponse.json({ data: { active } })),
    http.put(debugRoute, () => {
      active = true
      issued += 1
      return HttpResponse.json({ data: { key: `debug-sample-${issued}` } })
    }),
    http.delete(debugRoute, () => { active = false; return new HttpResponse(null, { status: 204 }) }),
  )
  const first = renderPage(<><MCPKeySection /><UserKeySection kind="debug" /></>)
  fireEvent.click(await screen.findByRole('button', { name: 'Create debug key' }))
  const key = await screen.findByLabelText('New debug key')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveValue('debug-sample-1')
  expect(screen.getByText('Authorization: Bearer <key>')).toBeInTheDocument()
  expect(screen.getByText('No active read key.')).toBeInTheDocument()
  first.unmount()
  renderPage(<UserKeySection kind="debug" />)
  await screen.findByText('Debug key active.')
  expect(screen.queryByLabelText('New debug key')).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Replace debug key' }))
  expect(await screen.findByLabelText('New debug key')).toHaveValue('debug-sample-2')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke debug key' }))
  expect(await screen.findByText('No active debug key.')).toBeInTheDocument()
  expect(screen.queryByLabelText('New debug key')).not.toBeInTheDocument()
})

it('keeps unified access opt-in and independent of read-only keys', async () => {
  const route = '/api/v1/me/mcp-unified-key'
  let issued = 0
  server.use(
    http.put(route, () => HttpResponse.json({ data: { key: 'unified-sample-' + ++issued } })),
    http.delete(route, () => new HttpResponse(null, { status: 204 })),
  )
  renderPage(<MCPAccess />)
  expect(await screen.findByText('No active unified key.')).toBeInTheDocument()
  expect(screen.getByText(/bypass gateway approvals/)).toBeVisible()
  expect(screen.getByText(/every assigned assistant all available tools/)).toHaveTextContent(/account deletion.*budgets, goals and transaction links/)
  expect(screen.queryByText(/only in Agent Gateway/)).not.toBeInTheDocument()
  expect(issued).toBe(0)
  fireEvent.click(screen.getByRole('button', { name: 'Create unified key' }))
  const key = await screen.findByLabelText('New unified key')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveValue('unified-sample-1')
  fireEvent.click(screen.getByRole('button', { name: 'Replace unified key' }))
  expect(await screen.findByLabelText('New unified key')).toHaveValue('unified-sample-2')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke unified key' }))
  expect(await screen.findByText('No active unified key.')).toBeVisible()
  expect(screen.queryByLabelText('New unified key')).not.toBeInTheDocument()
  fireEvent.click(screen.getByText(/Manage read-only/))
  expect(screen.getByText('No active debug key.')).toBeVisible()
  expect(screen.getByText('No active read key.')).toBeVisible()
})
