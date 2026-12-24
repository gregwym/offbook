import { render } from '@testing-library/react'
import { expect, it } from 'vitest'
import { TimeAgo } from './TimeAgo'

const now = () => new Date(2026, 11, 24, 14, 0).getTime()

it.each([
  ['2026-12-24T00:00:00Z', 'today'],
  ['2026-12-23T00:00:00Z', 'Wednesday'],
  ['2026-08-30T00:00:00Z', 'Aug 30'],
  ['2025-12-31T00:00:00Z', 'Dec 31, 2025'],
])('keeps the calendar day of a report dated %s', (when, label) => {
  const { container } = render(<TimeAgo when={when} now={now} />)
  expect(container).toHaveTextContent(new RegExp(`^${label}$`))
})

it('says how long ago a moment was', () => {
  const { container } = render(<TimeAgo when={new Date(2026, 11, 24, 11, 0, 1).toISOString()} now={now} />)
  expect(container).toHaveTextContent('3h ago')
})
