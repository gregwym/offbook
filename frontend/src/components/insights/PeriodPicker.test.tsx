import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { periodOf } from '../../lib/period'
import { useScopeStore } from '../../store/scopeStore'
import { PeriodPicker } from './PeriodPicker'

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2027, 0, 15, 12) })
})
afterEach(() => { vi.useRealTimers() })

const show = (choice: Parameters<typeof PeriodPicker>[0]['choice'], onChange = vi.fn(), extra: Partial<Parameters<typeof PeriodPicker>[0]> = {}) => {
  const result = render(
    <PeriodPicker name="Report period" choice={choice} period={periodOf(choice, '2027-01-15')} onChange={onChange} {...extra} />,
  )
  return { onChange, result }
}

it('steps one month either way for a single-month choice and disables next at this month', () => {
  const { onChange, result } = show({ key: 'month' })
  expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
  const next = screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement
  expect(next.disabled).toBe(true)
  expect(screen.getByRole('button', { name: 'Previous month' })).toBeVisible()
  fireEvent.click(next)
  expect(onChange).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
  expect(onChange).toHaveBeenLastCalledWith({ key: 'last-month' })

  onChange.mockClear()
  result.rerender(<PeriodPicker name="Report period" choice={{ key: 'last-month' }} period={periodOf({ key: 'last-month' }, '2027-01-15')} onChange={onChange} />)
  expect(screen.getByRole('button', { name: 'Report period: Last month' })).toBeVisible()
  expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
  expect(onChange).toHaveBeenLastCalledWith({ key: 'month' })
  fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
  expect(onChange).toHaveBeenLastCalledWith({ key: 'custom', from: '2026-11-01', to: '2026-11-30' })
})

it.each([
  ['3M', { key: '3m' }],
  ['1Y', { key: '1y' }],
  ['All time', { key: 'all' }],
  ['cross-month custom', { key: 'custom', from: '2026-12-05', to: '2026-12-20' }],
] as const)('shows no month arrows for %s', (_, choice) => {
  show(choice)
  expect(screen.queryByRole('button', { name: 'Previous month' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Next month' })).toBeNull()
})

it('shows month arrows for a custom range covering exactly one month', () => {
  const { onChange } = show({ key: 'custom', from: '2026-11-01', to: '2026-11-30' })
  expect(screen.getByRole('button', { name: 'Previous month' })).toBeVisible()
  const next = screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement
  expect(next.disabled).toBe(false)
  fireEvent.click(next)
  expect(onChange).toHaveBeenLastCalledWith({ key: 'last-month' })
})

it('opens the same time list from the middle and keeps arrows for Budgets when asked', () => {
  const onStep = vi.fn()
  const { onChange } = show({ key: '1y' }, vi.fn(), { onStep, stepNext: false })
  expect(screen.getByRole('button', { name: 'Previous month' })).toBeVisible()
  expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
  expect(onStep).toHaveBeenLastCalledWith(-1)
  fireEvent.click(screen.getByRole('button', { name: 'Report period: 1Y' }))
  const list = screen.getByRole('dialog', { name: 'Report period' })
  for (const name of ['This month', 'Last month', '3M', '6M', '1Y', '3Y', 'All time', 'Custom']) {
    expect(within(list).getByRole('button', { name })).toBeVisible()
  }
  fireEvent.click(within(list).getByRole('button', { name: '3M' }))
  expect(onChange).toHaveBeenLastCalledWith({ key: '3m' })
  expect(screen.queryByRole('dialog', { name: 'Report period' })).toBeNull()
})

it('closes an open list or unsaved custom days when the book switches', () => {
  useScopeStore.setState({ active: 'personal' })
  const { result } = show({ key: 'month' })
  fireEvent.click(screen.getByRole('button', { name: 'Report period: This month' }))
  expect(screen.getByRole('dialog', { name: 'Report period' })).toBeInTheDocument()
  act(() => { useScopeStore.setState({ active: 'household' }) })
  expect(screen.queryByRole('dialog', { name: 'Report period' })).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Report period: This month' }))
  fireEvent.click(screen.getByRole('button', { name: 'Custom' }))
  expect(screen.getByRole('dialog', { name: 'Custom period' })).toBeInTheDocument()
  act(() => { useScopeStore.setState({ active: 'personal' }) })
  expect(screen.queryByRole('dialog', { name: 'Custom period' })).toBeNull()
  result.unmount()
  useScopeStore.setState({ active: 'personal' })
})
