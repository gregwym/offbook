// What can be done with an account is in the menu at the end of its row.
// Without a name it is the first account listed.
export async function accountAction(page, action, account) {
  const menu = account
    ? page.getByRole('button', { name: `Manage ${account}`, exact: true })
    : page.getByRole('button', { name: /^Manage / }).first()
  await menu.click()
  await page.getByRole('menuitem', { name: action, exact: true }).click()
}
