import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { TransferMatchesModal } from './TransferMatchesModal'
import type { TransferCandidate } from '../api/transfers'
import type { Account } from '../types/account'

const accountByID = new Map<number, Account>(
  Array.from({ length: 8 }, (_, i) => {
    const id = i + 1
    return [id, { ...fx.account1, id, name: `Account ${id}` }]
  }),
)
const assetByID = new Map(fx.assets.map((asset) => [asset.id, asset]))

function candidate(
  id: number,
  accountA: number,
  accountB: number,
  countsInReports: boolean,
): TransferCandidate {
  return {
    transaction_a: {
      ...fx.transaction1,
      id: id * 2 - 1,
      account_id: accountA,
      amount: `-${id}.000000000000000000`,
    },
    transaction_b: {
      ...fx.transaction1,
      id: id * 2,
      account_id: accountB,
      amount: `${id}.000000000000000000`,
    },
    counts_in_reports: countsInReports,
  }
}

describe('TransferMatchesModal (#953)', () => {
  it('explains which pairs count, puts counting pairs first, and labels them', async () => {
    const candidates = [
      candidate(1, 1, 2, false),
      candidate(2, 3, 4, true),
      candidate(3, 5, 6, true),
      candidate(4, 7, 8, false),
    ]
    const bodies: unknown[] = []
    server.use(
      http.post('/api/v1/transfers/dismiss', async ({ request }) => {
        bodies.push(await request.json())
        return new HttpResponse(null, { status: 204 })
      }),
    )
    render(
      <TransferMatchesModal
        candidates={candidates}
        accountByID={accountByID}
        assetByID={assetByID}
        onClose={vi.fn()}
        onConfirmed={vi.fn()}
      />,
    )

    expect(
      screen.getByText(
        'These look like money moving between your own accounts. Pairs already filed under Transfer are left out of income and spending. Pairs marked “Still counts” are not, so they count in totals. Confirm the match to file both under Transfer; split lines keep their own categories. Choose “Not a transfer” to stop suggesting a pair; both keep their categories.',
      ),
    ).toBeInTheDocument()

    const rows = screen.getAllByRole('listitem')
    expect(rows).toHaveLength(4)
    expect(rows.map((row) => row.textContent?.match(/Account \d/)?.[0])).toEqual([
      'Account 3',
      'Account 5',
      'Account 1',
      'Account 7',
    ])
    expect(within(rows[0]).getByText('Still counts')).toHaveClass('bg-amber-50', 'text-amber-800', 'text-xs')
    expect(within(rows[1]).getByText('Still counts')).toBeInTheDocument()
    expect(within(rows[2]).queryByText('Still counts')).not.toBeInTheDocument()
    expect(within(rows[3]).queryByText('Still counts')).not.toBeInTheDocument()

    fireEvent.click(within(rows[0]).getByRole('button', { name: /not a transfer/i }))
    await waitFor(() => {
      expect(bodies).toEqual([
        { transaction_id_a: candidates[1].transaction_a.id, transaction_id_b: candidates[1].transaction_b.id },
      ])
    })
    expect(
      await screen.findByText('Marked as not a transfer. Both transactions keep their categories.'),
    ).toBeInTheDocument()
  })
})
