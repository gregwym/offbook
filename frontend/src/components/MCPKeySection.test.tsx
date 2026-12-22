import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage } from '../test/testUtils'
import { MCPKeySection } from './MCPKeySection'

const route = '/api/v1/me/mcp-key'

it('creates, replaces and revokes a key and shows its value only once', async () => {
  let active = false
  let issued = 0
  server.use(
    http.get(route, () => HttpResponse.json({ data: { active } })),
    http.put(route, () => {
      active = true
      return HttpResponse.json({ data: { key: `sample-${++issued}` } })
    }),
    http.delete(route, () => { active = false; return new HttpResponse(null, { status: 204 }) }),
  )
  const first = renderPage(<MCPKeySection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create key' }))
  const key = await screen.findByLabelText('New key')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveValue('sample-1')
  fireEvent.click(screen.getByRole('button', { name: 'Show key' }))
  expect(key).toHaveAttribute('type', 'text')
  expect(screen.getByText(/\/api\/v1\/mcp$/)).toBeInTheDocument()
  expect(screen.getByText('Authorization: Bearer <key>')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(screen.queryByLabelText('New key')).not.toBeInTheDocument()
  first.unmount()

  renderPage(<MCPKeySection />)
  await screen.findByText('Key active.')
  expect(screen.queryByLabelText('New key')).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Replace key' }))
  expect(await screen.findByLabelText('New key')).toHaveValue('sample-2')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke key' }))
  expect(await screen.findByText('No active key.')).toBeInTheDocument()
  expect(screen.queryByLabelText('New key')).not.toBeInTheDocument()
})

it('checks again after a change that could not be confirmed', async () => {
  server.use(http.put(route, () => new HttpResponse(null, { status: 500 })))
  renderPage(<MCPKeySection />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create key' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not confirm the change')
  fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
  expect(await screen.findByText('No active key.')).toBeInTheDocument()
})
