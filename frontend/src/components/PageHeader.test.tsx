import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { expect, it } from 'vitest'
import { HeaderAvatarContext } from './headerAvatar'
import { PageHeader } from './PageHeader'

const renderHeader = (ui: React.ReactNode) => render(<MemoryRouter>{ui}</MemoryRouter>)

it('lays out a computer header with own buttons, time and the switch fixed at the far right', () => {
  renderHeader(
    <PageHeader title="Reports" time={<span data-testid="time">This month</span>} scope={<span data-testid="scope">Book</span>}>
      <button type="button">Saved reports</button>
    </PageHeader>,
  )
  const header = screen.getByRole('banner')
  // On a phone the header itself has display contents; on a computer it is a row.
  expect(header.className).toContain('max-md:contents')
  expect(header.className).toContain('md:flex')
  const [titleRow, controls] = Array.from(header.children) as HTMLElement[]
  expect(titleRow.className).toContain('md:flex-1')
  expect(controls.className).toContain('md:flex-row-reverse')
  expect(controls.className).toContain('md:flex-wrap')

  const [timeBook, own] = Array.from(controls.children) as HTMLElement[]
  // Row-reverse puts the first DOM child at the right edge: time and switch
  // stay together on the right and the page's own buttons go to their left.
  expect(timeBook.className).toContain('md:shrink-0')
  expect(timeBook).toContainElement(screen.getByTestId('time'))
  expect(timeBook).toContainElement(screen.getByTestId('scope'))
  expect(own).toContainElement(screen.getByRole('button', { name: 'Saved reports' }))

  // Time comes before the switch, so the switch is the last thing on the right.
  const [timeBox, scopeBox] = Array.from(timeBook.children) as HTMLElement[]
  expect(timeBox).toContainElement(screen.getByTestId('time'))
  expect(scopeBox).toContainElement(screen.getByTestId('scope'))
  expect(timeBox.compareDocumentPosition(scopeBox) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  // Own buttons are not kept from wrapping: when room runs out they wrap first.
  expect(own.className).toContain('md:justify-end')
  expect(own.className).toContain('flex-wrap')
})

it('puts Goals’ switch at the far right with no time control beside it', () => {
  renderHeader(
    <PageHeader title="Goals" scope={<span data-testid="scope">Book</span>}>
      <button type="button">New goal</button>
    </PageHeader>,
  )
  const header = screen.getByRole('banner')
  const controls = header.children[1] as HTMLElement
  const [book, own] = Array.from(controls.children) as HTMLElement[]
  expect(book).toContainElement(screen.getByTestId('scope'))
  expect(book.className).toContain('md:shrink-0')
  expect(book.className).toContain('justify-end')
  expect(screen.queryByRole('group', { name: 'Book' })).toBeNull()
  expect(own).toContainElement(screen.getByRole('button', { name: 'New goal' }))
})

it('uses three phone rows with only the time and switch row sticky', () => {
  renderHeader(
    <HeaderAvatarContext.Provider value={<span data-testid="avatar">A</span>}>
      <PageHeader title="Insights" pinned time={<span data-testid="time">This month</span>} scope={<span data-testid="scope">Book</span>}>
        <button type="button">Refresh prices</button>
      </PageHeader>
    </HeaderAvatarContext.Provider>,
  )
  const header = screen.getByRole('banner')
  expect(header.className).toContain('max-md:contents')
  // Pinned sticks only on a computer; the phone sticks only the second row.
  expect(header.className).toContain('md:sticky')
  const sticky = Array.from(header.querySelectorAll<HTMLElement>('*')).filter((el) => el.className.includes('max-md:sticky'))
  expect(sticky).toHaveLength(1)
  expect(sticky[0].className).toContain('max-md:top-')
  expect(sticky[0].className).toContain('max-md:z-30')
  // Only one layer sticks: no sticky parent or child inside it.
  expect([...header.querySelectorAll<HTMLElement>('*')].filter((el) => el !== sticky[0] && /(^|\s)sticky(\s|$)/.test(el.className))).toEqual([])
  expect(sticky[0]).toContainElement(screen.getByTestId('time'))
  expect(sticky[0]).toContainElement(screen.getByTestId('scope'))
  // Row two is the time and switch row; time yields width while switch keeps its size.
  const [timeBox, scopeBox] = Array.from(sticky[0].children) as HTMLElement[]
  expect(timeBox.className).toContain('min-w-0')
  expect(timeBox.className).toContain('flex-1')
  expect(scopeBox.className).toContain('shrink-0')
  // Title row carries the avatar on a phone only.
  const [titleRow, controls] = Array.from(header.children) as HTMLElement[]
  expect(titleRow).toContainElement(screen.getByTestId('avatar'))
  expect(titleRow.querySelector('.md\\:hidden')).toContainElement(screen.getByTestId('avatar'))
  // The page's own buttons are the third row below the sticky one.
  const own = controls.children[1] as HTMLElement
  expect(own.className).toContain('flex-wrap')
  expect(own).toContainElement(screen.getByRole('button', { name: 'Refresh prices' }))
})
