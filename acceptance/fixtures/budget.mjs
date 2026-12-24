// A budget is one row of the list; the row opens everything about it.
export function budgetRow(page, name) {
  return page.getByRole('listitem').filter({ has: page.getByRole('heading', { name, exact: true }) })
}

export async function openBudget(page, name) {
  await page.getByRole('button', { name: `Open ${name} budget`, exact: true }).click()
  return page.getByRole('dialog', { name: `${name} budget`, exact: true })
}
