import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../../test/fixtures'
import { server } from '../../test/server'
import { renderPage, resetStores } from '../../test/testUtils'
import { useCategoriesStore } from '../../store/categoriesStore'
import type { Category } from '../../types/category'
import { SettingsPage } from '../../pages/SettingsPage'

const API = '/api/v1'
const coffee: Category = {
  ...fx.categoryGroceries,
  id: 12,
  name: 'Coffee',
  slug: 'coffee',
  icon: 'utensils',
  color: '#F59E0B',
  is_system: false,
  user_id: 1,
  parent_id: null,
}

describe('Settings categories appearance (#1164)', () => {
  beforeEach(() => resetStores())

  it('saves an icon and color from the row, updates the shared catalog, and keeps Cancel local', async () => {
    let current: Category[] = [{ ...fx.categoryGroceries, icon: 'shopping-cart', color: '#84CC16' }, coffee]
    const patches: unknown[] = []
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: current, total: current.length })),
      http.patch(`${API}/categories/12`, async ({ request }) => {
        const patch = (await request.json()) as Partial<Category>
        patches.push(patch)
        current = current.map((c) => (c.id === 12 ? { ...c, ...patch } : c))
        return HttpResponse.json({ data: current.find((c) => c.id === 12)! })
      }),
    )
    renderPage(
      <Routes><Route path="/settings/:section?" element={<SettingsPage />} /></Routes>,
      '/settings/categories',
    )
    await screen.findByRole('list', { name: 'Categories' })
    const row = () => screen.getByRole('button', { name: 'Edit Coffee' }).closest('li')!

    fireEvent.click(screen.getByRole('button', { name: 'Edit Coffee' }))
    const dialog = screen.getByRole('dialog', { name: 'Edit Coffee' })
    fireEvent.click(within(within(dialog).getByRole('group', { name: 'Icon' })).getByRole('button', { name: 'Plane' }))
    fireEvent.click(within(within(dialog).getByRole('group', { name: 'Color' })).getByRole('button', { name: 'Blue' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(patches).toEqual([{ icon: 'plane', color: '#3B82F6' }]))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit Coffee' })).toBeNull())
    expect(screen.getByRole('status')).toHaveTextContent('Updated “Coffee”')
    expect(row().querySelector('.lucide-plane')).not.toBeNull()
    expect(row().querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')
    expect(useCategoriesStore.getState().categories.find((c) => c.id === 12)).toMatchObject({
      icon: 'plane',
      color: '#3B82F6',
    })

    // A changed choice canceled in the drawer is not sent or cached.
    fireEvent.click(screen.getByRole('button', { name: 'Edit Coffee' }))
    const reopened = screen.getByRole('dialog', { name: 'Edit Coffee' })
    expect(within(within(reopened).getByRole('group', { name: 'Icon' })).getByRole('button', { name: 'Plane' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(within(reopened).getByRole('group', { name: 'Color' })).getByRole('button', { name: 'Blue' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(within(within(reopened).getByRole('group', { name: 'Color' })).getByRole('button', { name: 'Red' }))
    fireEvent.click(within(reopened).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'Edit Coffee' })).toBeNull()
    expect(patches).toHaveLength(1)
    expect(useCategoriesStore.getState().categories.find((c) => c.id === 12)).toMatchObject({ icon: 'plane', color: '#3B82F6' })
  })

  it('keeps the appearance controls read-only for an ordinary member', async () => {
    const writes: string[] = []
    useCategoriesStore.setState({ categories: [coffee], loaded: true, loading: false, error: null })
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [coffee], total: 1 })),
      http.patch(`${API}/categories/:id`, () => {
        writes.push('PATCH')
        return HttpResponse.json({ error: 'unexpected write' }, { status: 500 })
      }),
    )
    const { useAuthStore } = await import('../../store/authStore')
    useAuthStore.setState({ user: { id: 2, is_admin: false } })
    renderPage(
      <Routes><Route path="/settings/:section?" element={<SettingsPage />} /></Routes>,
      '/settings/categories',
    )
    await screen.findByText('Coffee')
    expect(screen.queryByRole('button', { name: 'Edit Coffee' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'New category' })).toBeNull()
    expect(writes).toEqual([])
  })

  it('offers Landmark in the icon choices, renders it on categories and saves it', async () => {
    let current: Category[] = [
      { ...coffee, icon: 'plane', color: '#F59E0B' },
      { ...coffee, id: 13, name: 'Bank', slug: 'bank', icon: 'landmark', color: '#3B82F6' },
    ]
    const patches: unknown[] = []
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: current, total: current.length })),
      http.patch(`${API}/categories/12`, async ({ request }) => {
        const patch = (await request.json()) as Partial<Category>
        patches.push(patch)
        current = current.map((c) => (c.id === 12 ? { ...c, ...patch } : c))
        return HttpResponse.json({ data: current.find((c) => c.id === 12)! })
      }),
    )
    renderPage(
      <Routes><Route path="/settings/:section?" element={<SettingsPage />} /></Routes>,
      '/settings/categories',
    )
    await screen.findByRole('list', { name: 'Categories' })
    // A category already storing landmark shows Landmark in Settings.
    expect(screen.getByRole('button', { name: 'Edit Bank' }).closest('li')!.querySelector('.lucide-landmark')).not.toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Edit Coffee' }))
    const dialog = screen.getByRole('dialog', { name: 'Edit Coffee' })
    const icons = within(dialog).getByRole('group', { name: 'Icon' })
    fireEvent.click(within(icons).getByRole('button', { name: 'Landmark' }))
    expect(within(dialog).getByText('Selected: Landmark')).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(patches).toEqual([{ icon: 'landmark' }]))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit Coffee' })).toBeNull())
    expect(screen.getByRole('button', { name: 'Edit Coffee' }).closest('li')!.querySelector('.lucide-landmark')).not.toBeNull()
    expect(useCategoriesStore.getState().categories.find((c) => c.id === 12)?.icon).toBe('landmark')
  })

  it('picks a merge target from the nested searchable picker with icons and without the deleted category', async () => {
    const food: Category = { ...coffee, id: 10, name: 'Food', slug: 'food', icon: 'utensils', color: '#F59E0B' }
    const cafe: Category = { ...coffee, id: 11, name: 'Cafe', slug: 'food-cafe', parent_id: 10, icon: 'landmark', color: '#3B82F6' }
    const doomed: Category = { ...coffee, id: 12, name: 'Old', slug: 'old', icon: 'gift', color: '#EC4899' }
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [food, cafe, doomed], total: 3 })),
      http.get(`${API}/categories/12/usage`, () => HttpResponse.json({
        data: { transactions: 1, splits: 0, rules: 0, budgets: 0, subcategories: 0 },
      })),
    )
    renderPage(
      <Routes><Route path="/settings/:section?" element={<SettingsPage />} /></Routes>,
      '/settings/categories',
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Old' }))
    fireEvent.click(screen.getByRole('button', { name: 'Delete or merge Old' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Move everything to' }))
    let list = screen.getByRole('listbox', { name: 'Move everything to' })
    let options = within(list).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Choose a category…', 'Uncategorized', 'Food', 'Cafe'])
    expect(within(list).queryByRole('option', { name: 'Old' })).toBeNull()
    expect(options[2].querySelector('.lucide-utensils')).not.toBeNull()
    expect(options[3]).toHaveClass('pl-8')
    expect(options[3].querySelector('.lucide-landmark')).not.toBeNull()
    expect(options[3].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#3B82F6')

    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'cafe' } })
    list = screen.getByRole('listbox', { name: 'Move everything to' })
    options = within(list).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Food / Cafe'])
    fireEvent.click(options[0])
    expect(screen.getByRole('button', { name: 'Move everything to' })).toHaveTextContent('Food / Cafe')
    expect(screen.getByRole('button', { name: 'Merge into “Cafe”' })).toBeVisible()
  })
})
