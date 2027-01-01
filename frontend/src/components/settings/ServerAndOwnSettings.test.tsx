import { beforeEach, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../../test/server'
import { renderPage, resetStores } from '../../test/testUtils'
import { PreferencesSection } from './PreferencesSection'
import { SignupSection } from './SignupSection'

beforeEach(() => resetStores())

// serve keeps one group of settings and records what was asked of it.
function serve(path: string, settings: Record<string, unknown>, refuse = false) {
  const changes: unknown[] = []
  server.use(
    http.get(`*/api/v1${path}`, () => HttpResponse.json({ data: settings })),
    http.patch(`*/api/v1${path}`, async ({ request }) => {
      const change = await request.json() as Record<string, unknown>
      changes.push(change)
      if (refuse) return HttpResponse.json({ error: 'not now', code: 'X' }, { status: 403 })
      Object.assign(settings, change)
      return HttpResponse.json({ data: settings })
    }),
  )
  return changes
}

it('an administrator chooses who can create an account', async () => {
  const changes = serve('/server/settings', { can_manage: true, auto_price_refresh: false, signup_mode: 'invite_only' })
  renderPage(<SignupSection />)
  expect(await screen.findByRole('radio', { name: /By invitation/ })).toBeChecked()
  fireEvent.click(screen.getByRole('radio', { name: /Open/ }))
  await waitFor(() => expect(screen.getByRole('radio', { name: /Open/ })).toBeChecked())
  expect(changes).toEqual([{ signup_mode: 'local_multi_tenant' }])
})

it('a refused change keeps the saved choice and says why', async () => {
  serve('/server/settings', { can_manage: true, auto_price_refresh: false, signup_mode: 'invite_only' }, true)
  renderPage(<SignupSection />)
  fireEvent.click(await screen.findByRole('radio', { name: /Open/ }))
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.getByRole('radio', { name: /By invitation/ })).toBeChecked()
})

it('others see who can create an account and cannot change it', async () => {
  serve('/server/settings', { can_manage: false, auto_price_refresh: false, signup_mode: 'invite_only' })
  renderPage(<SignupSection />)
  expect(await screen.findByText('By invitation.')).toBeVisible()
  expect(screen.queryByRole('radio')).toBeNull()
})

it('saves only the tax rate that changed and refuses one past 100', async () => {
  const changes = serve('/me/settings', { user_id: 1, classification_preferences: 'Costco is Groceries.', long_term_tax_rate: '20', short_term_tax_rate: '35' })
  renderPage(<PreferencesSection />)
  const long = await screen.findByLabelText('Long-term gains (%)')
  const save = within(screen.getByRole('region', { name: 'Tax rates' })).getByRole('button', { name: 'Save' })
  expect(save).toBeDisabled()
  fireEvent.change(long, { target: { value: '120' } })
  expect(screen.getByRole('alert')).toBeVisible()
  expect(save).toBeDisabled()
  fireEvent.change(long, { target: { value: '15' } })
  fireEvent.click(save)
  await waitFor(() => expect(changes).toEqual([{ long_term_tax_rate: '15' }]))
  expect(screen.getByLabelText('Your category preferences')).toHaveValue('Costco is Groceries.')
})
