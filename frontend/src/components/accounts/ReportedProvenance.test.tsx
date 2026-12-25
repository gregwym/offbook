import { render } from '@testing-library/react'
import { expect, it } from 'vitest'
import * as fx from '../../test/fixtures'
import type { Account } from '../../types/account'
import { ReportedProvenance } from './ReportedProvenance'

const now = new Date().toISOString()
const line = (account: Partial<Account>) =>
  render(<ReportedProvenance account={{ ...fx.account1, balance: '900', last_observed_at: now, last_observed_source: 'manual', ...account }} />).container

// #665: who reported the balance reads in the user's words, not the enum.
it('says who reported the balance without the source enum', () => {
  expect(line({})).toHaveTextContent('Reported just now by you')
  expect(line({ last_observed_source: 'plaid' })).toHaveTextContent('Reported just now by your bank')
  expect(line({ last_observed_source: 'pdf' })).toHaveTextContent('Reported just now from your statement')
})

// #673: a past-dated or since-moved report says what was reported, not a date
// stamped on today's balance.
it('says what was reported for a past day instead of dating today’s balance', () => {
  expect(line({ last_observed_balance: '900.000000000000000000' })).toHaveTextContent('Reported just now by you')
  const past = line({ last_observed_at: '2026-08-30T00:00:00Z', last_observed_balance: '1000' })
  expect(past).toHaveTextContent(/You reported \$1,000\.00 for Aug 30/)
  expect(past).not.toHaveTextContent(/Reported Aug 30/)
  expect(line({ balance: '850', last_observed_source: 'pdf', last_observed_balance: '900' })).toHaveTextContent(/Your statement showed \$900\.00 just now/)
  expect(line({ account_type: 'credit_card', balance: '-100', last_observed_balance: '-120' })).toHaveTextContent(/You reported −\$120\.00 just now/)
})
