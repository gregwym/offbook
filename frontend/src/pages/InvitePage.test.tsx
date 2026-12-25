import { useEffect } from 'react'
import { beforeEach, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import App from '../App'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'
import { server } from '../test/server'
import { resetStores } from '../test/testUtils'

const API = '*/api/v1'
let sent: { path: string; body: unknown }[]
let member: boolean
let address: string

function Address() {
  const { pathname, hash } = useLocation()
  useEffect(() => { address = pathname + hash }, [pathname, hash])
  return null
}

const answer = (path: string, status: number, body: object) =>
  http.post(`${API}${path}`, async ({ request }) => {
    sent.push({ path, body: await request.json() })
    if (status < 300 && path !== '/auth/signin') member = true
    return HttpResponse.json(body, { status })
  })

function open(signedIn: string | null, entry = '/invite#abc123') {
  server.use(
    http.get(`${API}/me`, () => signedIn
      ? HttpResponse.json({ data: { id: 7, user_id: 7, email: signedIn, is_admin: false } })
      : HttpResponse.json({ error: 'sign in' }, { status: 401 })),
    http.get(`${API}/me/scope`, () => HttpResponse.json({ data: member
      ? { active: 'household', available: ['personal', 'household'], household_id: 10 }
      : { active: 'personal', available: ['personal'], household_id: null } })),
  )
  render(<MemoryRouter initialEntries={[entry]}><App /><Address /></MemoryRouter>)
}

const fill = (password: string) => {
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'mia@example.com' } })
  fireEvent.change(screen.getByLabelText(/^Password/), { target: { value: password } })
}

beforeEach(() => {
  resetStores()
  sent = []
  member = false
  useAuthStore.setState({ user: null, hydrated: false })
  useScopeStore.setState({ hydrated: false })
})

it('signs a new member up and opens the household', async () => {
  server.use(answer('/auth/signup-with-invite', 201, { data: { id: 7, email: 'mia@example.com', is_admin: false } }))
  open(null)
  expect(await screen.findByRole('heading', { name: 'Join the household' })).toBeVisible()
  expect(address).toBe('/invite')
  expect(sent).toEqual([])
  fill('long enough password')
  fireEvent.click(screen.getByRole('button', { name: 'Create account and join' }))
  await waitFor(() => expect(address).toBe('/h/insights'))
  expect(sent).toEqual([{ path: '/auth/signup-with-invite', body: { email: 'mia@example.com', password: 'long enough password', invite_token: 'abc123' } }])
})

it('signs in without using the invite, says who is joining, then joins', async () => {
  server.use(
    answer('/auth/signin', 200, { data: { id: 7, email: 'mia@example.com', is_admin: false } }),
    answer('/invites/accept', 200, { data: {} }),
  )
  open(null)
  fireEvent.click(await screen.findByRole('button', { name: 'Sign in' }))
  fill('password')
  fireEvent.click(screen.getAllByRole('button', { name: 'Sign in' })[0])
  const accept = await screen.findByRole('button', { name: 'Accept invite' })
  expect(screen.getByText('mia@example.com')).toBeVisible()
  expect(sent.map((s) => s.path)).toEqual(['/auth/signin'])
  await waitFor(() => expect(accept).toBeEnabled())
  fireEvent.click(accept)
  await waitFor(() => expect(address).toBe('/h/insights'))
  expect(sent[1]).toEqual({ path: '/invites/accept', body: { token: 'abc123' } })
})

it('names the account of someone already signed in and lets them change it', async () => {
  let signedOut = false
  server.use(http.post(`${API}/auth/signout`, () => { signedOut = true; return new HttpResponse(null, { status: 204 }) }))
  open('ben@example.com')
  expect(await screen.findByText('ben@example.com')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Use another account' }))
  expect(await screen.findByRole('heading', { name: 'Sign in to accept your invite' })).toBeVisible()
  expect(signedOut).toBe(true)
  expect(address).toBe('/invite')
})

it.each([
  ['INVITE_EXPIRED', 410, /has expired. Ask whoever sent it/],
  ['INVITE_ACCEPTED', 409, /already been used. Ask whoever sent it/],
  ['INVITE_NOT_FOUND', 404, /Open the link from the message again/],
  ['ALREADY_MEMBER', 409, /already in a household/],
])('says what to do about %s', async (code, status, text) => {
  server.use(answer('/invites/accept', status, { error: 'no', code }))
  open('ben@example.com')
  fireEvent.click(await screen.findByRole('button', { name: 'Accept invite' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(text)
  expect(address).toBe('/invite')
})

it('turns to signing in when the email already has an account', async () => {
  server.use(answer('/auth/signup-with-invite', 409, { error: 'taken', code: 'EMAIL_TAKEN' }))
  open(null)
  await screen.findByRole('heading', { name: 'Join the household' })
  fill('long enough password')
  fireEvent.click(screen.getByRole('button', { name: 'Create account and join' }))
  expect(await screen.findByRole('heading', { name: 'Sign in to accept your invite' })).toBeVisible()
  expect(screen.getByRole('alert')).toHaveTextContent('Sign in to accept the invite')
  expect(screen.getByLabelText('Email')).toHaveValue('mia@example.com')
})

it('asks for the whole link when the token is missing', async () => {
  open(null, '/invite')
  expect(await screen.findByRole('heading', { name: 'Open your invite link again' })).toBeVisible()
  expect(screen.queryByLabelText('Email')).toBeNull()
})
