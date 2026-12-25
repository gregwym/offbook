// choosePeriod picks the days the whole Insights page is about.
export async function choosePeriod(page, label) {
  await page.getByRole('button', { name: /^Analysis period: / }).last().click()
  await page.getByRole('dialog', { name: 'Analysis period' }).getByRole('button', { name: label, exact: true }).click()
}
