import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import * as reports from '../api/reports'
import { EMPTY_REPORT_FILTERS, type ReportDetailQuery } from '../lib/reports'
import type { ReportDetails } from '../types/reports'
import { useReportTransactions } from './useReportTransactions'

afterEach(() => { vi.restoreAllMocks() })

const query: ReportDetailQuery = {
  from: '2026-12-01', to: '2027-01-01', direction: 'spending', groupBy: 'category',
  filter: EMPTY_REPORT_FILTERS,
}

function page(offset: number, ids: number[]): ReportDetails {
  return {
    from: query.from, to: query.to, direction: query.direction, group_by: query.groupBy,
    currency: 'USD', total: ids.length, amount_total: String(ids.length), limit: 25, offset,
    data: ids.slice(offset, offset + 25).map((id) => ({
      transaction_id: id, date: '2026-12-01', merchant: 'Market', account_id: 1,
      account_name: 'Checking', amount: '1', categories: ['Groceries'], refund: false, split: false,
    })),
  }
}

it('keeps a third page requested while the first two pages refresh after an edit', async () => {
  const ids = Array.from({ length: 52 }, (_, i) => i + 1)
  const edited = ids.filter((id) => id !== 26)
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  const get = vi.spyOn(reports, 'getReportTransactions')
    .mockResolvedValueOnce(page(0, ids))
    .mockResolvedValueOnce(page(25, ids))
    .mockResolvedValueOnce(page(0, edited))
    .mockImplementationOnce(async () => { await gate; return page(25, edited) })
    .mockResolvedValueOnce(page(50, edited))

  const { result, rerender } = renderHook((version) => useReportTransactions('personal', query, version), { initialProps: 0 })
  await waitFor(() => expect(result.current.rows).toHaveLength(25))
  await act(async () => result.current.loadMore())
  expect(result.current.rows).toHaveLength(50)

  await act(async () => rerender(1))
  expect(get.mock.calls.map(([, params]) => params.offset)).toEqual([0, 25, 0, 25])
  // The last page can resolve immediately, but the refreshed second page is still waiting.
  await act(async () => result.current.loadMore())
  expect(get).toHaveBeenCalledTimes(4)
  expect(result.current.loadingMore).toBe(true)
  await act(async () => release())
  expect(result.current.rows.map((row) => row.transaction_id)).toEqual(edited)
  expect(get.mock.calls.map(([, params]) => params.offset)).toEqual([0, 25, 0, 25, 50])
  expect(result.current.hasMore).toBe(false)
  expect(result.current.loadingMore).toBe(false)
})
