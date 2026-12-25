import { beforeEach, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import App from './App'
import { useAuthStore } from './store/authStore'
import { server } from './test/server'
import { resetStores } from './test/testUtils'

beforeEach(() => {
  resetStores()
  useAuthStore.setState({ user: null, hydrated: false })
})

const open = () => render(<MemoryRouter initialEntries={['/settings/about']}><App /></MemoryRouter>)

it.each(['setup/status', 'me'])('keeps the page that was asked for while %s gives no answer', async (path) => {
  let down = true
  server.use(http.get(`*/api/v1/${path}`, () => down ? HttpResponse.json({ error: 'bad gateway' }, { status: 502 }) : undefined))
  open()
  expect(await screen.findByRole('heading', { name: 'Can’t reach Offbook' })).toBeVisible()
  expect(screen.queryByLabelText('Password')).toBeNull()
  down = false
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('heading', { name: 'About' }, { timeout: 5000 })).toBeVisible()
})

it('asks to sign in when the server says nobody is', async () => {
  server.use(http.get('*/api/v1/me', () => HttpResponse.json({ error: 'sign in' }, { status: 401 })))
  open()
  expect(await screen.findByLabelText('Password')).toBeVisible()
})

it('opens Offbook after a sign-in that follows an outage', async () => {
  let down = true
  server.use(
    http.get('*/api/v1/setup/status', () => down ? HttpResponse.error() : undefined),
    http.post('*/api/v1/auth/signin', () => HttpResponse.json({ data: { id: 1, is_admin: false } })),
  )
  render(<MemoryRouter initialEntries={['/signin']}><App /></MemoryRouter>)
  expect(await screen.findByText(/Couldn’t reach Offbook/)).toBeVisible()
  down = false
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'a@example.com' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'long enough password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  await waitFor(() => expect(screen.queryByLabelText('Password')).toBeNull())
  expect(await screen.findAllByRole('navigation', { name: 'Main' })).not.toHaveLength(0)
})
