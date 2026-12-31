import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { BalancePlan } from './BalancePlan'

describe('BalancePlan differences', () => {
  it('names the day, statement balance, ledger balance and difference in one sentence', () => {
    const { container } = render(<BalancePlan currency="USD" plan={{
      before: '215', after: '215',
      differences: [{ day: '2026-02-28T00:00:00Z', kind: 'closing', reported: '220', ledger: '-4780', difference: '5000' }],
    }} />)
    expect(container).toHaveTextContent(/On .*Feb 28.* the statement reports \$220\.00 while your ledger has .\$4,780\.00 \(difference \$5,000\.00\)\./)
  })

  it('names the months no statement covers when the difference sits in a gap', () => {
    const { container } = render(<BalancePlan currency="USD" plan={{
      before: '130', after: '130',
      differences: [{
        day: '2026-01-01T00:00:00Z', kind: 'opening', reported: '100', ledger: '90', difference: '10',
        missing_from: '2026-02-01T00:00:00Z', missing_to: '2026-02-28T00:00:00Z',
      }],
    }} />)
    expect(container).toHaveTextContent(/No statement covers .*Feb 1.* to .*Feb 28.*\. On .*Jan 1.* the statement reports \$100\.00 while your ledger has \$90\.00 \(difference \$10\.00\)\./)
  })

  it('shows a short note instead of a missing-months difference that other waiting files cover', () => {
    const { container } = render(<BalancePlan currency="USD" plan={{
      before: '130', after: '130',
      differences: [{
        day: '2026-04-01T00:00:00Z', kind: 'opening', reported: '1000', ledger: '900', difference: '100',
        missing_from: '2026-03-01T00:00:00Z', missing_to: '2026-03-31T00:00:00Z', deferred: true,
      }],
    }} />)
    expect(container).toHaveTextContent('Once the earlier files are saved, this will be checked again.')
    expect(container).not.toHaveTextContent(/No statement covers/)
    expect(container).not.toHaveTextContent(/difference \$100/)
  })
})
