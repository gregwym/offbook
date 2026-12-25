import { describe, expect, it } from 'vitest'
import { closingLabel, type PeriodChoice, periodOf, readChoice, stepLabel, writeChoice } from './period'

const days = (choice: PeriodChoice, day = '2026-12-24', start?: string) => {
  const p = periodOf(choice, day, start)
  return [p.from, p.to, p.interval, p.previous && `${p.previous.from} ${p.previous.to}`, p.past]
}

describe('periodOf', () => {
  it.each([
    ['month', ['2026-12-01', '2026-12-25', 'day', '2026-11-01 2026-11-25', false]],
    ['last-month', ['2026-11-01', '2026-12-01', 'day', '2026-10-01 2026-11-01', true]],
    ['3m', ['2026-09-24', '2026-12-25', 'day', '2026-06-24 2026-09-24', false]],
    // Jun 24 is a Wednesday, so the first week starts on Jun 21.
    ['6m', ['2026-06-21', '2026-12-25', 'week', '2025-12-16 2026-06-21', false]],
    ['1y', ['2026-01-01', '2026-12-25', 'month', '2025-01-01 2025-12-25', false]],
    ['3y', ['2024-01-01', '2026-12-25', 'quarter', '2021-01-01 2023-12-25', false]],
  ] as const)('%s', (key, want) => expect(days({ key })).toEqual(want))

  it('compares the end of a long month with the end of a short one', () => {
    expect(days({ key: 'month' }, '2026-03-31')[3]).toBe('2026-02-01 2026-03-01')
    expect(days({ key: 'last-month' }, '2026-01-01')).toEqual(['2025-12-01', '2026-01-01', 'day', '2025-11-01 2025-12-01', true])
    expect(days({ key: '3y' }, '2026-05-10')[0]).toBe('2023-07-01')
  })

  it.each([
    ['2026-10-02', 'day'],
    ['2026-07-01', 'week'],
    ['2025-03-04', 'month'],
    ['2019-03-04', 'quarter'],
  ])('all time from %s is read by %s, with nothing to compare with', (start, interval) => {
    expect(days({ key: 'all' }, '2026-12-24', start)).toEqual([start, '2026-12-25', interval, null, false])
  })

  it('compares custom days with as many before, and a whole month with the month before', () => {
    expect(days({ key: 'custom', from: '2026-10-10', to: '2026-10-19' })).toEqual(['2026-10-10', '2026-10-20', 'day', '2026-09-30 2026-10-10', true])
    expect(days({ key: 'custom', from: '2026-03-01', to: '2026-03-31' })[3]).toBe('2026-02-01 2026-03-01')
    expect(days({ key: 'custom', from: '2026-12-20', to: '2026-12-24' })[4]).toBe(false)
  })
})

describe('the choice in the address', () => {
  it('survives a round trip next to other parameters', () => {
    const custom = { key: 'custom', from: '2026-10-10', to: '2026-10-19' } as const
    const params = writeChoice(new URLSearchParams('tab=x'), custom)
    expect(readChoice(params)).toEqual(custom)
    expect(writeChoice(params, { key: '6m' }).toString()).toBe('tab=x&period=6m')
    expect(writeChoice(params, { key: 'month' }).toString()).toBe('tab=x')
  })

  it.each(['period=2w', 'period=custom', 'period=custom&from=2026-02-30&to=2026-03-01', 'period=custom&from=2026-03-02&to=2026-03-01'])('reads %s as this month', (query) => {
    expect(readChoice(new URLSearchParams(query))).toEqual({ key: 'month' })
  })
})

it('names a step by the days it holds', () => {
  expect(stepLabel({ from: '2026-12-05', to: '2026-12-06' })).toBe('Dec 5, 2026')
  expect(stepLabel({ from: '2026-11-01', to: '2026-12-01' })).toBe('November 2026')
  expect(stepLabel({ from: '2026-10-01', to: '2027-01-01' })).toBe('Q4 2026')
  expect(stepLabel({ from: '2026-12-01', to: '2026-12-25' })).toBe('Dec 1 – Dec 24, 2026')
  expect(closingLabel('2026-11-30', 'month')).toBe('November 2026')
  expect(closingLabel('2026-11-30', 'day')).toBe('Nov 30, 2026')
  expect(closingLabel('2026-12-24', 'month')).toBe('Dec 24, 2026')
})
