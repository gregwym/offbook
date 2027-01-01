import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, deleteThrowawayUsers, get, post, signin } from '../fixtures/state.mjs'

// An owner copies one link. Someone new joins with it by signing up; someone
// with an account signs in and accepts. Opening, reloading and signing in do
// not use the invite.
test('invite people with a link', async ({ page, browser, baseURL }, testInfo) => {
  const suite = `invite-${testInfo.project.name}`
  const { viewport, isMobile, hasTouch } = testInfo.project.use
  try {
    const owner = await createThrowawayUser({ suite })
    const existing = await createThrowawayUser({ suite })
    const cookie = await signin(owner.email, owner.password)
    await post(cookie, '/household', { name: 'Invite Household' })

    await signIn(page, owner.email, owner.password)
    await page.goto('/settings/members')
    await page.getByRole('button', { name: 'Invite member' }).click()
    await page.getByRole('button', { name: 'Create invite' }).click()
    const link = await page.getByLabel('Invite link').inputValue()
    expect(link).toMatch(new RegExp(`^${baseURL}/invite#[0-9a-f]{64}$`))
    await page.getByRole('button', { name: 'Copy link' }).click()
    await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible()
    await expectNoOverflow(page)
    await testInfo.attach('invite', { body: await page.screenshot(), contentType: 'image/png' })
    await page.getByRole('button', { name: 'Done' }).click()
    // What the clipboard holds, as pasted into a message.
    await page.evaluate(() => {
      const message = document.body.appendChild(document.createElement('textarea'))
      message.id = 'message'
      message.focus()
    })
    await page.keyboard.press('ControlOrMeta+V')
    await expect(page.locator('#message')).toHaveValue(link)

    const context = await browser.newContext({ baseURL, viewport, isMobile, hasTouch })
    const guest = await context.newPage()
    const asked: string[] = []
    guest.on('request', (request) => asked.push(request.url()))
    await guest.goto(link)
    await expect(guest.getByRole('heading', { name: 'Join the household' })).toBeVisible()
    await expect(guest).toHaveURL(`${baseURL}/invite`)
    await guest.reload()
    await expect(guest.getByRole('button', { name: 'Create account and join' })).toBeVisible()
    await expectNoOverflow(guest)
    await testInfo.attach('join', { body: await guest.screenshot(), contentType: 'image/png' })
    await guest.getByLabel('Email').fill(`qa+${suite}-new-${Date.now()}@offbook.local`)
    await guest.getByLabel(/^Password/).fill('synthetic new member')
    await guest.getByRole('button', { name: 'Create account and join' }).click()
    await expect(guest).toHaveURL(/\/h\/insights$/)
    await expect(guest.getByRole('heading', { name: 'Insights', level: 1 })).toBeVisible()
    expect((await get(cookie, '/household')).data.members).toHaveLength(2)

    // The same link again, now for someone who has an account.
    await context.clearCookies()
    await guest.goto('/signin')
    await expect(guest.getByText('Open the invite link you were sent')).toBeVisible()
    await guest.goto(link)
    await guest.getByRole('button', { name: 'Sign in' }).click()
    await guest.getByLabel('Email').fill(existing.email)
    await guest.getByLabel('Password').fill(existing.password)
    await guest.locator('form').getByRole('button', { name: 'Sign in' }).click()
    await expect(guest.getByText(existing.email)).toBeVisible()
    await testInfo.attach('accept', { body: await guest.screenshot(), contentType: 'image/png' })
    await guest.getByRole('button', { name: 'Accept invite' }).click()
    await expect(guest.getByRole('alert')).toContainText('already been used')

    const invite = await post(cookie, '/household/invites', { role: 'view_only' })
    await guest.goto(`/invite#${invite.data.token}`)
    await expect(guest).toHaveURL(`${baseURL}/invite`)
    await expect(guest.getByText(existing.email)).toBeVisible()
    expect((await get(cookie, '/household')).data.members).toHaveLength(2)
    await guest.getByRole('button', { name: 'Accept invite' }).click()
    await expect(guest).toHaveURL(/\/h\/insights$/)
    const members = (await get(cookie, '/household')).data.members
    expect(members.find((m: { user_id: number }) => m.user_id === existing.id).role).toBe('view_only')

    // No address that was asked for carries a token.
    expect(asked.filter((url) => /[0-9a-f]{64}/.test(new URL(url).pathname + new URL(url).search))).toEqual([])
    await context.close()
  } finally {
    await deleteThrowawayUsers(suite)
  }
})
