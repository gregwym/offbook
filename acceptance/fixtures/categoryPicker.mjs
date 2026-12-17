import { expect } from '@playwright/test'

// The shared category picker (#959) is a button that opens a searchable
// listbox. These helpers drive that real interaction in acceptance journeys.
export function categoryTrigger(scope, name) {
  return scope.getByRole('button', { name, exact: true }).locator('visible=true')
}

export async function chooseCategory(scope, triggerName, optionName, search) {
  const trigger = categoryTrigger(scope, triggerName)
  await trigger.click()
  const page = typeof scope.page === 'function' ? scope.page() : scope
  if (search !== undefined) {
    await page.getByRole('combobox', { name: 'Search categories' }).fill(search)
  }
  await page.getByRole('listbox', { name: triggerName }).getByRole('option', { name: optionName, exact: true }).click()
  return trigger
}
