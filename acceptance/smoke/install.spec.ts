import { expect, test } from '@playwright/test'

// What a phone reads when Offbook is added to its home screen (#1105).
test('can be added to a home screen as an app', async ({ page, request }) => {
  await page.goto('/signin')
  const cdp = await page.context().newCDPSession(page)
  const { url, errors, data } = await cdp.send('Page.getAppManifest')
  expect(new URL(url).pathname).toBe('/manifest.json')
  expect(errors).toEqual([])
  const manifest = JSON.parse(data ?? '')
  expect(manifest).toMatchObject({ name: 'Offbook', display: 'standalone', start_url: '/' })

  // An iPhone takes its icon from the page, Android from the manifest.
  const apple = await page.locator('link[rel="apple-touch-icon"]').getAttribute('href')
  const icons = [{ src: apple, sizes: '180x180' }, ...manifest.icons]
  for (const { src, sizes } of icons) {
    const png = await (await request.get(src)).body()
    // An address nothing answers to gives the page itself, not a picture.
    expect(png.subarray(1, 4).toString(), src).toBe('PNG')
    expect(`${png.readUInt32BE(16)}x${png.readUInt32BE(20)}`, src).toBe(sizes)
  }
})
