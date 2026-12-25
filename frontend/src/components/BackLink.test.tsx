import { expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { Link, MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { useTabState } from '../lib/origin'
import { BackLink } from './BackLink'
import { DetailLink } from './DetailLink'

function Address() {
  const { pathname, search } = useLocation()
  return <output>{pathname + search}</output>
}

function Tabs() {
  const tab = useTabState()
  return <Link to="/accounts/7/holdings" state={tab('/accounts/7/holdings')}>Holdings</Link>
}

const show = (start: string) => render(
  <MemoryRouter initialEntries={['/accounts', start]}>
    <Address />
    <Routes>
      <Route path="/insights" element={<DetailLink to="/accounts/7">Checking</DetailLink>} />
      <Route path="/accounts/:id/*" element={<><BackLink to="/accounts" label="Accounts" /><Tabs /></>} />
      <Route path="/accounts" element={null} />
    </Routes>
  </MemoryRouter>,
)

it('returns to the page the link was on, past the tabs in between', () => {
  show('/insights?period=3m')
  fireEvent.click(screen.getByRole('link', { name: 'Checking' }))
  fireEvent.click(screen.getByRole('link', { name: 'Holdings' }))
  // The tab that is open already adds no step.
  fireEvent.click(screen.getByRole('link', { name: 'Holdings' }))
  fireEvent.click(screen.getByRole('link', { name: 'Back to Insights' }))
  expect(screen.getByRole('status')).toHaveTextContent('/insights?period=3m')
})

it('opens the usual page when nothing led here', () => {
  show('/accounts/7')
  fireEvent.click(screen.getByRole('link', { name: 'Back to Accounts' }))
  expect(screen.getByRole('status')).toHaveTextContent(/^\/accounts$/)
})
