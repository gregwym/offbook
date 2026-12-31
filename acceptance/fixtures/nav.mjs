// The phone bar holds the first four tabs; the rest open from More.
// On a wider screen every tab is a link in the sidebar.
export async function navigateMain(page, name) {
  const direct = page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name, exact: true }).filter({ visible: true })
  if (await direct.count()) {
    await direct.first().click()
    return
  }
  await page.getByRole('button', { name: 'More', exact: true }).filter({ visible: true }).click()
  await page.getByRole('menu', { name: 'More pages' }).getByRole('menuitem', { name, exact: true }).click()
}
