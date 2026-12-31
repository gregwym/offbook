import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { expect, it } from 'vitest'
import { useOriginState } from './origin'

function OriginProbe() {
  const state = useOriginState()
  return <output>{state?.origin.label ?? 'none'}:{state?.origin.path ?? ''}</output>
}

it('names the shared account ledger address as the account origin', () => {
  render(
    <MemoryRouter initialEntries={['/accounts/7/transactions?transaction=3']}>
      <OriginProbe />
    </MemoryRouter>,
  )
  expect(screen.getByText('Account:/accounts/7/transactions?transaction=3')).toBeInTheDocument()
})
