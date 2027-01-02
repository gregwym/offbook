import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Category } from '../../types/category'
import { CategoryDrawer } from './CategoryDrawer'

const COFFEE: Category = {
  id: 12,
  user_id: 1,
  parent_id: null,
  name: 'Coffee',
  slug: 'coffee',
  icon: 'utensils',
  color: '#F59E0B',
  is_system: false,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

function mount(category: Category = COFFEE, onUpdate = vi.fn().mockResolvedValue(undefined)) {
  const onClose = vi.fn()
  const view = render(
    <CategoryDrawer
      category={category}
      groups={[category]}
      replacements={[]}
      onUpdate={onUpdate}
      onDelete={vi.fn()}
      onClose={onClose}
    />,
  )
  return { onUpdate, onClose, view, dialog: screen.getByRole('dialog', { name: `Edit ${category.name}` }) }
}

function groups(dialog: HTMLElement) {
  return {
    icon: within(dialog).getByRole('group', { name: 'Icon' }),
    color: within(dialog).getByRole('group', { name: 'Color' }),
  }
}

const preview = (dialog: HTMLElement) => dialog.querySelector<HTMLElement>('[data-appearance-preview] > span')!

describe('CategoryDrawer appearance editor (#1164)', () => {
  it('shows the current icon and color and previews each choice immediately', () => {
    const { dialog } = mount()
    const { icon, color } = groups(dialog)

    expect(within(icon).getByRole('button', { name: 'Dining' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(icon).getByText(/Dining/)).toBeInTheDocument()
    expect(within(color).getByRole('button', { name: 'Amber' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(color).getByText(/#F59E0B/)).toBeInTheDocument()
    expect(preview(dialog).getAttribute('style')).toContain('#F59E0B')

    fireEvent.click(within(icon).getByRole('button', { name: 'Plane' }))
    expect(within(icon).getByRole('button', { name: 'Plane' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(icon).getByRole('button', { name: 'Dining' })).toHaveAttribute('aria-pressed', 'false')
    expect(within(icon).getByText(/Plane/)).toBeInTheDocument()
    expect(preview(dialog).innerHTML).toContain('lucide-plane')

    fireEvent.click(within(color).getByRole('button', { name: 'Blue' }))
    expect(within(color).getByRole('button', { name: 'Blue' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(color).getByRole('button', { name: 'Amber' })).toHaveAttribute('aria-pressed', 'false')
    expect(within(color).getByText(/#3B82F6/)).toBeInTheDocument()
    expect(preview(dialog).getAttribute('style')).toContain('#3B82F6')

    const custom = within(color).getByLabelText('Custom color') as HTMLInputElement
    fireEvent.change(custom, { target: { value: '#123456' } })
    expect(custom.value).toBe('#123456')
    expect(within(color).getByText(/#123456/)).toBeInTheDocument()
    expect(within(color).getByRole('button', { name: 'Blue' })).toHaveAttribute('aria-pressed', 'false')
    expect(preview(dialog).getAttribute('style')).toContain('#123456')
  })

  it('falls back to Tag and the stable default color when the category has none', () => {
    const { dialog } = mount({ ...COFFEE, id: 3, icon: null, color: null })
    const { icon, color } = groups(dialog)
    expect(within(icon).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-pressed', 'true')
    // id 3 maps to the fourth palette color, Violet.
    expect(within(color).getByRole('button', { name: 'Violet' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(color).getByText(/#8B5CF6/)).toBeInTheDocument()
  })

  it('saves only the icon when only the icon changes', async () => {
    const { dialog, onUpdate, onClose } = mount()
    const { icon } = groups(dialog)
    fireEvent.click(within(icon).getByRole('button', { name: 'Plane' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onUpdate).toHaveBeenCalledWith({ icon: 'plane' }))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('saves only the color when only the color changes', async () => {
    const { dialog, onUpdate, onClose } = mount()
    const { color } = groups(dialog)
    fireEvent.click(within(color).getByRole('button', { name: 'Blue' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onUpdate).toHaveBeenCalledWith({ color: '#3B82F6' }))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('saves icon and color together', async () => {
    const { dialog, onUpdate } = mount()
    const { icon, color } = groups(dialog)
    fireEvent.click(within(icon).getByRole('button', { name: 'Plane' }))
    fireEvent.change(within(color).getByLabelText('Custom color'), { target: { value: '#a1b2c3' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onUpdate).toHaveBeenCalledWith({ icon: 'plane', color: '#A1B2C3' }))
  })

  it('sends null to clear an icon back to Tag', async () => {
    const { dialog, onUpdate } = mount()
    fireEvent.click(within(groups(dialog).icon).getByRole('button', { name: 'Tag' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onUpdate).toHaveBeenCalledWith({ icon: null }))
  })

  it('closes without saving when nothing changed', async () => {
    const { dialog, onUpdate, onClose } = mount()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(onUpdate).not.toHaveBeenCalled()
  })

  it('discards preview choices on Cancel and reopen', () => {
    const { dialog, onUpdate, onClose, view } = mount()
    fireEvent.click(within(groups(dialog).icon).getByRole('button', { name: 'Plane' }))
    fireEvent.click(within(groups(dialog).color).getByRole('button', { name: 'Blue' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(onUpdate).not.toHaveBeenCalled()
    expect(onClose).toHaveBeenCalledOnce()

    view.unmount()
    const reopened = mount()
    expect(within(groups(reopened.dialog).icon).getByRole('button', { name: 'Dining' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(groups(reopened.dialog).color).getByRole('button', { name: 'Amber' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('keeps the preview and lets the person adjust and retry after a save failure', async () => {
    const onUpdate = vi.fn().mockRejectedValueOnce(new Error('Cannot save right now.')).mockResolvedValueOnce(undefined)
    const { dialog, onClose } = mount(COFFEE, onUpdate)
    fireEvent.click(within(groups(dialog).icon).getByRole('button', { name: 'Plane' }))
    fireEvent.click(within(groups(dialog).color).getByRole('button', { name: 'Blue' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent('Cannot save right now.')
    expect(screen.getByRole('dialog', { name: 'Edit Coffee' })).toBeInTheDocument()
    expect(within(groups(dialog).icon).getByRole('button', { name: 'Plane' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(groups(dialog).color).getByRole('button', { name: 'Blue' })).toHaveAttribute('aria-pressed', 'true')
    expect(onClose).not.toHaveBeenCalled()

    // Adjusting a choice clears the error and the next Save sends the full
    // last-picked combination against the original category.
    fireEvent.click(within(groups(dialog).color).getByRole('button', { name: 'Red' }))
    expect(within(dialog).queryByRole('alert')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onUpdate).toHaveBeenLastCalledWith({ icon: 'plane', color: '#EF4444' }))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('keeps keyboard-reachable named controls in their original footer positions', () => {
    const { dialog } = mount()
    const { icon, color } = groups(dialog)
    for (const button of [...within(icon).getAllByRole('button'), ...within(color).getAllByRole('button')]) {
      expect(button.tagName).toBe('BUTTON')
      expect(button).not.toHaveAttribute('tabindex', '-1')
      expect(button).toHaveAccessibleName()
    }
    expect(within(color).getByLabelText('Custom color')).toHaveAttribute('type', 'color')
    const footer = dialog.querySelector<HTMLElement>('.sheet-foot')!
    const labels = within(footer).getAllByRole('button').map((b) => b.textContent)
    expect(labels).toEqual(['Cancel', 'Save'])
  })

  it('protects the Fixed assets role category from move and delete', () => {
    const fixedAssets: Category = {
      ...COFFEE, id: 31, name: 'Fixed assets', slug: 'fixed-assets', icon: 'home', color: '#64748B', is_system: true,
    }
    const { dialog } = mount(fixedAssets)
    expect(within(dialog).getByText(/Reports depend on this category/)).toBeInTheDocument()
    expect(within(dialog).queryByLabelText('Group under')).toBeNull()
    expect(within(dialog).queryByRole('button', { name: 'Delete or merge Fixed assets' })).toBeNull()
  })
})
