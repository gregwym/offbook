import { fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { CategoryPicker, type PickerCategory } from './CategoryPicker'

const cats: PickerCategory[] = [
  { id: 10, name: 'Food', parent_id: null },
  { id: 11, name: 'Coffee', parent_id: 10 },
  { id: 20, name: 'Drinks', parent_id: null },
  { id: 21, name: 'Coffee', parent_id: 20 },
  { id: 30, name: 'Travel', parent_id: null },
]

function Harness({
  disabled, onNew = vi.fn(), onChange = vi.fn(), extras = [] as { value: string; label: string }[], initial = '',
}: {
  disabled?: boolean
  onNew?: (name: string) => void
  onChange?: (value: string) => void
  extras?: { value: string; label: string }[]
  initial?: string
}) {
  const [value, setValue] = useState(initial)
  return <>
    <CategoryPicker label="Pick a category" value={value} placeholder="Choose a category…" categories={cats}
      extras={extras} disabled={disabled} onChange={(next) => { onChange(next); setValue(next) }}
      onNew={onNew} />
    <output data-testid="picked">{value}</output>
  </>
}

describe('CategoryPicker', () => {
  it('nests children under their parent and selects by id with the full path', () => {
    const onChange = vi.fn()
    render(<Harness onChange={onChange} />)
    const trigger = screen.getByRole('button', { name: 'Pick a category' })
    expect(trigger).toHaveTextContent('Choose a category…')
    fireEvent.click(trigger)
    expect(screen.getByRole('combobox', { name: 'Search categories' })).toHaveFocus()
    const list = screen.getByRole('listbox', { name: 'Pick a category' })
    const options = within(list).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Food', 'Coffee', 'Drinks', 'Coffee', 'Travel', '+ New category'])
    expect(options[1]).toHaveClass('pl-8')
    expect(options[3]).toHaveClass('pl-8')
    expect(options[0]).not.toHaveClass('pl-8')
    fireEvent.click(options[1])
    expect(onChange).toHaveBeenCalledWith('11')
    expect(screen.getByTestId('picked')).toHaveTextContent('11')
    expect(screen.getByRole('button', { name: 'Pick a category' })).toHaveTextContent('Food / Coffee')
    expect(screen.getByRole('button', { name: 'Pick a category' })).toHaveFocus()
  })

  it('searches same-name categories by full path and keeps their ids distinct', () => {
    const onChange = vi.fn()
    render(<Harness onChange={onChange} />)
    fireEvent.click(screen.getByRole('button', { name: 'Pick a category' }))
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'coffee' } })
    const options = screen.getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Food / Coffee', 'Drinks / Coffee', '+ New category'])
    fireEvent.click(options[1])
    expect(onChange).toHaveBeenCalledWith('21')
    expect(screen.getByRole('button', { name: 'Pick a category' })).toHaveTextContent('Drinks / Coffee')
  })

  it('keeps empty values as extras and supports keyboard choose, escape and disabled', () => {
    const onChange = vi.fn()
    const onNew = vi.fn()
    render(<Harness initial="11" extras={[{ value: '', label: 'Uncategorized' }]} onChange={onChange} onNew={onNew} />)
    const trigger = screen.getByRole('button', { name: 'Pick a category' })
    fireEvent.click(trigger)
    const search = screen.getByRole('combobox', { name: 'Search categories' })
    expect(search).toHaveFocus()
    fireEvent.keyDown(search, { key: 'Escape' })
    expect(screen.queryByRole('listbox', { name: 'Pick a category' })).toBeNull()
    expect(trigger).toHaveFocus()

    fireEvent.click(trigger)
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'travel' } })
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Enter' })
    expect(onChange).toHaveBeenLastCalledWith('30')
    expect(screen.getByTestId('picked')).toHaveTextContent('30')

    fireEvent.click(screen.getByRole('button', { name: 'Pick a category' }))
    const uncategorized = screen.getByRole('option', { name: 'Uncategorized' })
    fireEvent.click(uncategorized)
    expect(onChange).toHaveBeenLastCalledWith('')
    expect(screen.getByTestId('picked')).toHaveTextContent('')

    fireEvent.click(screen.getByRole('button', { name: 'Pick a category' }))
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: '  Pets  ' } })
    const newOption = screen.getByRole('option', { name: '+ New category' })
    expect(screen.getAllByRole('option').at(-1)).toBe(newOption)
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search categories' }), { key: 'Enter' })
    expect(onNew).toHaveBeenCalledWith('Pets')
    expect(screen.getByRole('button', { name: 'Pick a category' })).toHaveFocus()
  })

  it('does not open or dispatch when disabled', () => {
    const onChange = vi.fn()
    const onNew = vi.fn()
    render(<Harness disabled onChange={onChange} onNew={onNew} />)
    const trigger = screen.getByRole('button', { name: 'Pick a category' })
    expect(trigger).toBeDisabled()
    fireEvent.click(trigger)
    expect(screen.queryByRole('listbox', { name: 'Pick a category' })).toBeNull()
    expect(onChange).not.toHaveBeenCalled()
    expect(onNew).not.toHaveBeenCalled()
  })
})
