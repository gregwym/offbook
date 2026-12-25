import { expect } from '@playwright/test'

// A transaction's row shows its merchant; its buttons are named after the bank
// description. The arrow at the end of the row opens everything else.
export function txRow(page, label) {
  return page.getByRole('row').filter({ has: page.getByRole('button', { name: `Open ${label}`, exact: true }) })
}

export async function openTx(page, label) {
  const drawer = page.getByRole('dialog', { name: `Transaction ${label}`, exact: true })
  if (!(await drawer.isVisible())) await page.getByRole('button', { name: `Open ${label}`, exact: true }).click()
  await expect(drawer).toBeVisible()
  return drawer
}

export async function txAction(page, label, name) {
  const drawer = await openTx(page, label)
  await drawer.getByRole('button', { name, exact: true }).click()
}

export async function closeTx(page) {
  const drawer = page.getByRole('dialog', { name: /^Transaction / })
  await drawer.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(drawer).toHaveCount(0)
}
