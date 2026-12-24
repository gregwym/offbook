import { acceptanceBaseURL } from './env.mjs'
import { signin } from './state.mjs'

// signIn opens the app as a user who already has a session. The sign-in form
// itself is covered by the smoke spec.
export async function signIn(page, email, password) {
  const [name, ...value] = (await signin(email, password)).split('=')
  await page.context().addCookies([{ name, value: value.join('='), url: acceptanceBaseURL() }])
  await page.goto('/')
  await page.waitForURL(/\/insights|\/accounts/)
}
